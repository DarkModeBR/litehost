package panelbackup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"litehost/internal/panel/backups"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

const (
	// SettingLast holds the last attempt (Status JSON); SettingLastOK the last successful one.
	SettingLast   = "panel_backup_last"
	SettingLastOK = "panel_backup_last_ok"

	// EventType is the hub event of a panel backup's progress (Phase running|done|failed).
	EventType = "panel.backup"

	catchUpAge     = 26 * time.Hour
	stallTimeout   = 2 * time.Minute
	confirmTimeout = 65 * time.Second // panel.backup.confirm waits up to 60 s on the agent
	heavyKey       = "painel"         // heavy-transfer slot when the panel has no local machine
)

var (
	// ErrRunning: a panel backup is already being made.
	ErrRunning = errors.New("Já existe um backup do painel em andamento.")
	// ErrNoTarget: no machine other than the panel's own is online to keep the copy.
	ErrNoTarget = errors.New("Nenhuma outra máquina online para guardar o backup do painel.")

	errStalled = errors.New("A transferência parou de responder.")
	errEarly   = errors.New("A máquina que guarda o backup encerrou a conexão antes do fim.")
)

// Status is a panel backup attempt as recorded in the settings (SettingLast / SettingLastOK).
type Status struct {
	At       int64  `json:"at"` // unix seconds
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	Size     int64  `json:"size"`
	Error    string `json:"error"`
}

// Service makes the panel's daily backup: a Snapshot streamed (panel-put tunnel) to a machine
// that is not the panel's own and, when possible, in another cloud account; it counts only
// once that machine confirms it stored exactly the bytes sent (panel.backup.confirm).
type Service struct {
	St      *store.Store
	Hub     *hub.Hub
	Jobs    *jobs.Jobs
	Backups *backups.Service // its PickTarget chooses the machine
	DataDir string
	Now     func() time.Time // nil → time.Now

	mu      sync.Mutex
	running bool

	// test hooks
	confirmWait time.Duration
	stall       time.Duration
	emit        func(hub.Event)
	pick        func() (string, bool, error) // replaces Target
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) event(phase, msg string, n int64) {
	ev := hub.Event{Type: EventType, Phase: phase, Message: msg, Bytes: n}
	if s.emit != nil {
		s.emit(ev)
		return
	}
	s.Hub.Broadcast(ev)
}

// Running reports whether a panel backup is being made now.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// begin takes the single panel-backup slot (ErrRunning when taken); end releases it.
func (s *Service) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return ErrRunning
	}
	s.running = true
	return nil
}

func (s *Service) end() {
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

func (s *Service) status(key string) (Status, bool, error) {
	v, err := s.St.GetSetting(key)
	if errors.Is(err, store.ErrNotFound) {
		return Status{}, false, nil
	}
	if err != nil {
		return Status{}, false, err
	}
	var st Status
	if json.Unmarshal([]byte(v), &st) != nil {
		return Status{}, false, nil
	}
	return st, true, nil
}

// Last returns the last attempt (found=false when there was none).
func (s *Service) Last() (Status, bool, error) { return s.status(SettingLast) }

// LastOK returns the last successful backup (found=false when there was none).
func (s *Service) LastOK() (Status, bool, error) { return s.status(SettingLastOK) }

// errInternal is recorded for a panic in a panel backup.
var errInternal = errors.New("Erro interno durante o backup do painel.")

// recordFailure records a failed attempt and tells the browsers; it never panics itself (it
// runs from the recovery of a panic).
func (s *Service) recordFailure(st Status) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico ao registrar a falha do backup do painel", "panic", fmt.Sprint(r))
		}
	}()
	s.record(st)
	s.event("failed", st.Error, 0)
}

func (s *Service) record(st Status) {
	b, _ := json.Marshal(st)
	if err := s.St.SetSetting(SettingLast, string(b)); err != nil {
		slog.Error("falha ao registrar o backup do painel", "error", err.Error())
	}
	if st.Error == "" {
		if err := s.St.SetSetting(SettingLastOK, string(b)); err != nil {
			slog.Error("falha ao registrar o backup do painel", "error", err.Error())
		}
	}
}

// localNode is the panel's own machine (Node{} when there is none).
func localNode(nodes []store.Node) store.Node {
	for _, n := range nodes {
		if n.IsLocal {
			return n
		}
	}
	return store.Node{}
}

// Target picks the machine for the next panel backup with the bot backups' rule, the panel's
// own machine standing for the bot's: never the panel's machine, another cloud account when
// one is online (sameAccount=false), else one of the same account; the machine of the last
// good copy is kept while it qualifies.
func (s *Service) Target() (nodeID string, sameAccount bool, err error) {
	if s.pick != nil {
		return s.pick()
	}
	nodes, err := s.St.ListNodes()
	if err != nil {
		return "", false, err
	}
	var lastHolder string
	var lastSize int64
	if ok, found, _ := s.LastOK(); found {
		lastHolder, lastSize = ok.NodeID, ok.Size
	}
	id, same, err := s.Backups.PickTarget(localNode(nodes), nodes, lastHolder, lastSize)
	if errors.Is(err, backups.ErrNoTarget) {
		return "", false, ErrNoTarget
	}
	return id, same, err
}

func (s *Service) nodeName(id string) string {
	nodes, _ := s.St.ListNodes()
	for _, n := range nodes {
		if n.ID == id {
			return n.Name
		}
	}
	return ""
}

// Run makes a panel backup now and waits for it. A failure (no machine, transfer, confirm) is
// recorded as the last attempt and returned. ErrRunning when one is already in progress. A
// panic anywhere in it is recovered and recorded as a failure (it runs on the scheduler's
// goroutine, which must survive).
func (s *Service) Run(ctx context.Context) (out Status, outErr error) {
	if err := s.begin(); err != nil {
		return Status{}, err
	}
	defer s.end()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no backup do painel", "panic", fmt.Sprint(r))
			out = Status{At: time.Now().Unix(), Error: errInternal.Error()}
			outErr = errInternal
			s.recordFailure(out)
		}
	}()
	s.event("running", "Preparando o backup do painel…", 0)
	target, _, err := s.Target()
	if err != nil {
		st := Status{At: s.now().Unix(), Error: err.Error()}
		s.recordFailure(st)
		return st, err
	}
	return s.transfer(ctx, target)
}

// Start begins a panel backup in the background (the API's "Fazer agora"). ErrRunning and
// ErrNoTarget are returned at once, with nothing recorded.
func (s *Service) Start() (err error) {
	if err := s.begin(); err != nil {
		return err
	}
	started := false
	defer func() { // a panic before the goroutine owns the slot must not keep it taken
		if r := recover(); r != nil {
			slog.Error("pânico ao iniciar o backup do painel", "panic", fmt.Sprint(r))
			err = errInternal
		}
		if !started {
			s.end()
		}
	}()
	target, _, err := s.Target()
	if err != nil {
		return err
	}
	s.event("running", "Preparando o backup do painel…", 0)
	started = true
	go func() {
		defer s.end()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("pânico no backup do painel", "panic", fmt.Sprint(r))
			}
		}()
		_, _ = s.transfer(context.Background(), target)
	}()
	return nil
}

// Daily runs after each day's round of bot backups (Scheduler.AfterBots).
func (s *Service) Daily(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no backup diário do painel", "panic", fmt.Sprint(r))
		}
	}()
	if _, err := s.Run(ctx); err != nil && !errors.Is(err, ErrRunning) {
		slog.Warn("backup do painel falhou", "error", err.Error())
	}
}

// CatchUp runs a panel backup when the last attempt is missing, failed, or older than 26 h
// (Scheduler.AfterCatchUp, at the panel's start): a restart alone does not back up again.
func (s *Service) CatchUp(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no backup atrasado do painel", "panic", fmt.Sprint(r))
		}
	}()
	last, found, err := s.Last()
	if err != nil {
		slog.Error("falha ao ler o estado do backup do painel", "error", err.Error())
		return
	}
	if found && last.Error == "" && s.now().Sub(time.Unix(last.At, 0)) <= catchUpAge {
		return
	}
	slog.Info("fazendo o backup do painel atrasado")
	s.Daily(ctx)
}

func (s *Service) heavySlot() string {
	nodes, _ := s.St.ListNodes()
	if n := localNode(nodes); n.ID != "" {
		return n.ID // the panel's machine is the source, like a bot transfer from it
	}
	return heavyKey
}

// transfer streams a snapshot to target and records the outcome. The caller holds the slot.
func (s *Service) transfer(ctx context.Context, target string) (out Status, outErr error) {
	st := Status{At: s.now().Unix(), NodeID: target, NodeName: s.nodeName(target)}
	fail := func(err error) (Status, error) {
		st.Size, st.Error = 0, message(err)
		s.recordFailure(st)
		slog.Warn("backup do painel falhou", "node", target, "error", st.Error)
		return st, errors.New(st.Error)
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no backup do painel", "panic", fmt.Sprint(r))
			out, outErr = fail(errInternal)
		}
	}()

	s.event("running", "Aguardando a vez para copiar…", 0)
	release, err := s.Jobs.Heavy(ctx, s.heavySlot())
	if err != nil {
		return fail(err)
	}
	defer release()
	s.event("running", "Copiando o painel…", 0)

	name := s.now().Format("20060102-150405")
	args, _ := json.Marshal(protocol.PanelPutArgs{Name: name})
	tctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	conn, err := s.Hub.OpenTunnel(tctx, target, protocol.TunnelOpenReq{Kind: protocol.TunnelPanelPut, Args: args})
	if err != nil {
		return fail(holderErr(err))
	}
	defer conn.CloseNow()
	// The holder only reads; a close from it before the end (disk full, bad name) is its
	// failure, and its reason cancels the snapshot.
	go func() {
		_, rerr := io.Copy(io.Discard, tunnel.NewReader(context.WithoutCancel(tctx), conn))
		if rerr == nil {
			rerr = errEarly
		}
		cancel(rerr)
	}()

	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	stop := make(chan struct{})
	go s.watch(tctx, cancel, &last, stop)
	pw := &progressWriter{w: tunnel.NewWriter(tctx, conn), last: &last}
	err = s.snapshot(tctx, pw)
	close(stop)
	if err == nil && tctx.Err() != nil {
		err = tctx.Err()
	}
	if err != nil {
		if cause := context.Cause(tctx); tctx.Err() != nil && cause != nil && ctx.Err() == nil {
			err = cause
		}
		_ = tunnel.CloseErr(conn, message(err))
		return fail(err)
	}
	n := pw.n.Load()
	if err := tunnel.CloseOK(conn); err != nil {
		slog.Debug("fechamento do túnel do backup do painel", "error", err.Error())
	}

	s.event("running", "Conferindo a cópia na máquina de destino…", n)
	cctx, ccancel := context.WithTimeout(ctx, s.confirmLimit())
	err = s.Hub.Call(cctx, target, protocol.TypePanelBackupConfirm, protocol.PanelBackupConfirmReq{Name: name, Size: n}, nil)
	ccancel()
	if err != nil {
		return fail(holderErr(err))
	}
	st.Size = n
	s.record(st)
	s.event("done", "Backup do painel concluído.", n)
	slog.Info("backup do painel concluído", "node", target, "name", name, "bytes", n)
	return st, nil
}

func (s *Service) confirmLimit() time.Duration {
	if s.confirmWait > 0 {
		return s.confirmWait
	}
	return confirmTimeout
}

// watch cancels the transfer (cause errStalled) when no byte has moved for the stall limit.
func (s *Service) watch(ctx context.Context, cancel context.CancelCauseFunc, last *atomic.Int64, stop <-chan struct{}) {
	limit := s.stall
	if limit <= 0 {
		limit = stallTimeout
	}
	t := time.NewTicker(max(limit/8, 10*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			if time.Since(time.Unix(0, last.Load())) > limit {
				cancel(errStalled)
				return
			}
		}
	}
}

type progressWriter struct {
	w    io.Writer
	n    atomic.Int64
	last *atomic.Int64
}

func (p *progressWriter) Write(b []byte) (int, error) {
	k, err := p.w.Write(b)
	p.n.Add(int64(k))
	p.last.Store(time.Now().UnixNano())
	return k, err
}

func holderErr(err error) error {
	switch {
	case errors.Is(err, hub.ErrNodeOffline):
		return errors.New("A máquina que guarda o backup ficou offline.")
	case errors.Is(err, hub.ErrTimeout):
		return errors.New("A máquina que guarda o backup não respondeu a tempo.")
	case err.Error() == "tipo de túnel desconhecido" || err.Error() == "comando desconhecido":
		return errors.New("O agente da máquina escolhida é de uma versão sem o backup do painel. Atualize o agente dessa máquina.")
	}
	return err
}

func message(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "A operação foi cancelada."
	case errors.Is(err, context.DeadlineExceeded):
		return "Tempo esgotado."
	}
	return err.Error()
}

// ErrBusyDownload: a download waits for the panel backup in progress (both copy the database).
var ErrBusyDownload = errors.New("Aguarde o backup do painel em andamento terminar para baixar uma cópia.")

// CheckDownload reports whether a download would start now: no panel backup in progress
// (it would wait for it) and room in the data dir for the temporary copy of the database.
func (s *Service) CheckDownload() error {
	if s.Running() {
		return ErrBusyDownload
	}
	return CheckSpace(s.DataDir)
}

// snapshot writes a Snapshot of the panel's database to w through a connection of its own:
// the store has a single connection, which VACUUM INTO would hold for the whole copy,
// stalling every request; in WAL mode this reader blocks no one.
func (s *Service) snapshot(ctx context.Context, w io.Writer) error {
	path := filepath.Join(s.DataDir, dbName)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("Banco do painel não encontrado em %s: %v", s.DataDir, err)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?"+q.Encode())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return Snapshot(ctx, db, s.DataDir, w)
}

// Download streams a fresh snapshot of the panel into w, holding a heavy-transfer slot (the
// temporary database copy costs disk and I/O on the panel's small machine).
func (s *Service) Download(ctx context.Context, w io.Writer) error {
	release, err := s.Jobs.Heavy(ctx, s.heavySlot())
	if err != nil {
		return err
	}
	defer release()
	return s.snapshot(ctx, w)
}
