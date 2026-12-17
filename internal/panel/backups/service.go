// Package backups keeps daily copies of every bot's files on another machine (preferably in
// another cloud account), so a VPS that disappears does not take its bots' data with it.
//
// A backup streams the bot's archive from its machine (tunnel "archive") through the panel to
// the holder machine (tunnel "store-put"); it counts as done only once the holder confirms it
// stored exactly the bytes the panel relayed (backup.confirm).
package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

const (
	stallTimeout   = 2 * time.Minute  // abort a transfer when no bytes flow for this long
	confirmTimeout = 65 * time.Second // backup.confirm waits up to 60 s on the agent
	cleanupTimeout = 20 * time.Second
	eventEvery     = time.Second // progress events at most this often
	keepFailed     = 3           // failed attempts kept in the list per bot
	copyBuffer     = 32 << 10
)

// keep is how many successful backups of each kind a bot keeps.
var keep = map[string]int{store.BackupAuto: 7, store.BackupManual: 5, store.BackupSafety: 1}

var (
	// ErrBusy: another job (deploy, backup, restore, move, rollback) holds the bot.
	ErrBusy = errors.New("Já existe uma operação em andamento neste bot.")
	// ErrBotOffline: the bot's own machine is offline, so there is nothing to copy from.
	ErrBotOffline = errors.New("A máquina do bot está offline.")
	// ErrNotFound: no such backup for this bot.
	ErrNotFound = errors.New("Backup não encontrado.")
	// ErrRunning: the backup is still being made.
	ErrRunning = errors.New("Este backup ainda está em andamento.")
	// ErrNotReady: the backup did not finish successfully, so there is no file to read.
	ErrNotReady = errors.New("Este backup não terminou com sucesso.")
	// ErrUnavailable: the machine that holds the backup is offline.
	ErrUnavailable = errors.New("A máquina que guarda este backup está offline.")
	// ErrInUse: the backup is being restored or downloaded right now.
	ErrInUse = errors.New("Este backup está em uso agora (sendo restaurado ou baixado); tente de novo depois.")

	errStalled = errors.New("A transferência parou de responder.")
)

// Service makes, lists, prunes, downloads and deletes bot backups.
type Service struct {
	St   *store.Store
	Hub  *hub.Hub
	Jobs *jobs.Jobs
	Now  func() time.Time // nil → time.Now

	mu        sync.Mutex
	protected map[string]int // backup id → how many users hold it (restore, download)

	// test hooks
	online      func(nodeID string) bool
	caps        func(nodeID, c string) bool
	free        func(nodeID string) (int64, bool)
	stall       time.Duration
	confirmWait time.Duration
	emit        func(hub.Event)    // nil → Hub.Broadcast
	stage       func(stage string) // called at points of transfer ("pipe", "confirmed")
	restoreWait time.Duration      // restore.confirm deadline (restore.go)
	ghostRetry  time.Duration      // retry interval of dropGhost (restore.go)
	startRetry  time.Duration      // pause before startAgain's second try (restore.go)
}

// Protect keeps the given backups from being removed (by retention or Delete) until release
// is called. A restore protects the backup it reads for its whole duration; a download does too.
func (s *Service) Protect(ids ...string) (release func()) {
	s.mu.Lock()
	if s.protected == nil {
		s.protected = map[string]int{}
	}
	for _, id := range ids {
		s.protected[id]++
	}
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			for _, id := range ids {
				if s.protected[id]--; s.protected[id] <= 0 {
					delete(s.protected, id)
				}
			}
			s.mu.Unlock()
		})
	}
}

func (s *Service) isProtected(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protected[id] > 0
}

func (s *Service) hook(stage string) {
	if s.stage != nil {
		s.stage(stage)
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) isOnline(nodeID string) bool {
	if s.online != nil {
		return s.online(nodeID)
	}
	return s.Hub.Online(nodeID)
}

// freeBytes is the machine's free disk according to its latest metrics (known=false when it
// has sent none).
func (s *Service) freeBytes(nodeID string) (int64, bool) {
	if s.free != nil {
		return s.free(nodeID)
	}
	m, ok := s.Hub.LatestMetrics(nodeID)
	if !ok || m.Node.DiskTotalGB <= 0 {
		return 0, false
	}
	free := (m.Node.DiskTotalGB - m.Node.DiskUsedGB) * (1 << 30)
	if free < 0 {
		free = 0
	}
	return int64(free), true
}

func (s *Service) stallLimit() time.Duration {
	if s.stall > 0 {
		return s.stall
	}
	return stallTimeout
}

func (s *Service) confirmLimit() time.Duration {
	if s.confirmWait > 0 {
		return s.confirmWait
	}
	return confirmTimeout
}

// ValidKind reports whether kind is auto, manual or seguranca.
func ValidKind(kind string) bool {
	_, ok := keep[kind]
	return ok
}

// event tells the browsers how the backup is going ("bot.job"). A safety backup is a step of
// a restore: it reports under the restore job and leaves done/failed to the restore.
func (s *Service) event(bot store.Bot, kind, phase, msg string, n int64) {
	job := "backup"
	if kind == store.BackupSafety {
		if phase != "running" {
			return
		}
		job, msg = "restore", "Backup de segurança: "+msg
	}
	s.jobEvent(bot, job, phase, msg, n)
}

// jobEvent sends a bot.job event: progress of a long operation on the bot.
func (s *Service) jobEvent(bot store.Bot, job, phase, msg string, n int64) {
	s.broadcast(hub.Event{Type: "bot.job", NodeID: bot.NodeID, BotID: bot.ID, Job: job, Phase: phase, Message: msg, Bytes: n})
}

func (s *Service) broadcast(ev hub.Event) {
	if s.emit != nil {
		s.emit(ev)
		return
	}
	s.Hub.Broadcast(ev)
}

// Run makes a backup of the bot now, holding the bot's job lock for the whole transfer
// (ErrBusy if another job holds it). It returns the backup record as it ended; a failed
// backup is recorded (status failed with its message) and its error returned.
func (s *Service) Run(ctx context.Context, botID, kind string) (store.Backup, error) {
	if !ValidKind(kind) {
		return store.Backup{}, errors.New("tipo de backup inválido")
	}
	unlock, ok := s.Jobs.TryLock(botID, "backup")
	if !ok {
		return store.Backup{}, ErrBusy
	}
	defer unlock()
	return s.RunLocked(ctx, botID, kind)
}

// RunLocked is Run for a caller that already holds the bot's job lock (a restore taking its
// safety backup). The backups in protect are kept by the retention that runs at the end (a
// restore passes the backup it is about to read; it should hold Protect for the whole restore).
func (s *Service) RunLocked(ctx context.Context, botID, kind string, protect ...string) (store.Backup, error) {
	if len(protect) > 0 {
		release := s.Protect(protect...)
		defer release()
	}
	bot, rec, err := s.prepare(botID, kind)
	if errors.Is(err, ErrBotOffline) || errors.Is(err, ErrNoTarget) {
		rec = store.Backup{ID: protocol.NewBackupID(), BotID: botID, Kind: kind, Status: store.BackupFailed,
			Error: err.Error(), CreatedAt: s.now()}
		if cerr := s.St.CreateBackup(rec); cerr != nil {
			slog.Error("falha ao registrar backup", "bot", botID, "error", cerr.Error())
		}
		s.event(bot, kind, "failed", err.Error(), 0)
		s.pruneFailed(botID)
		return rec, err
	}
	if err != nil {
		return store.Backup{}, err
	}
	return s.transfer(ctx, bot, rec)
}

// Start begins a backup in the background and returns its (running) record. The checks that
// can fail at once — job lock, bot machine offline, no holder — fail here, with nothing recorded.
func (s *Service) Start(botID, kind string) (store.Backup, error) {
	if !ValidKind(kind) {
		return store.Backup{}, errors.New("tipo de backup inválido")
	}
	unlock, ok := s.Jobs.TryLock(botID, "backup")
	if !ok {
		return store.Backup{}, ErrBusy
	}
	bot, rec, err := s.prepare(botID, kind)
	if err != nil {
		unlock()
		return store.Backup{}, err
	}
	s.event(bot, kind, "running", "Preparando o backup…", 0)
	go func() {
		defer unlock()
		defer func() { // transfer recovers its own panics; this is the last line of defence
			if r := recover(); r != nil {
				slog.Error("pânico no backup", "bot", bot.ID, "backup", rec.ID, "panic", fmt.Sprint(r))
			}
		}()
		_, _ = s.transfer(context.Background(), bot, rec)
	}()
	return rec, nil
}

// prepare loads the bot, checks its machine is online, picks the holder and records the
// running backup. bot is filled in whenever it exists.
func (s *Service) prepare(botID, kind string) (store.Bot, store.Backup, error) {
	bot, err := s.St.GetBot(botID)
	if err != nil {
		return store.Bot{}, store.Backup{}, err
	}
	if !s.isOnline(bot.NodeID) {
		return bot, store.Backup{}, ErrBotOffline
	}
	nodes, err := s.St.ListNodes()
	if err != nil {
		return bot, store.Backup{}, err
	}
	botNode := store.Node{ID: bot.NodeID}
	for _, n := range nodes {
		if n.ID == bot.NodeID {
			botNode = n
		}
	}
	list, err := s.St.ListBackups(botID)
	if err != nil {
		return bot, store.Backup{}, err
	}
	var last store.Backup
	for _, b := range list {
		if b.Status == store.BackupOK {
			last = b
			break
		}
	}
	target, same, err := s.PickTarget(botNode, nodes, last.NodeID, last.Size)
	if err != nil {
		return bot, store.Backup{}, err
	}
	rec := store.Backup{ID: protocol.NewBackupID(), BotID: botID, NodeID: target, Kind: kind,
		Status: store.BackupRunning, SameAccount: same, CreatedAt: s.now()}
	if v, err := s.St.CurrentVersion(botID); err == nil {
		rec.VersionID = v.ID
	}
	if err := s.St.CreateBackup(rec); err != nil {
		return bot, store.Backup{}, err
	}
	return bot, rec, nil
}

// transfer streams the archive of bot into rec's holder and records the outcome. A panic
// inside it is recovered: the backup is recorded failed and a failed event is sent.
func (s *Service) transfer(ctx context.Context, bot store.Bot, rec store.Backup) (out store.Backup, outErr error) {
	cleanup := false
	var fail func(err error) (store.Backup, error)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no backup", "bot", bot.ID, "backup", rec.ID, "panic", fmt.Sprint(r))
			out, outErr = fail(errors.New("Erro interno durante o backup."))
		}
	}()
	fail = func(err error) (store.Backup, error) {
		msg := message(err)
		if cleanup { // drop whatever the holder may have kept of this attempt
			s.deleteOnHolder(rec.NodeID, protocol.BackupDeleteReq{BotID: bot.ID, BackupIDs: []string{rec.ID}})
		}
		if ferr := s.St.FinishBackup(rec.ID, 0, msg); ferr != nil {
			slog.Error("falha ao registrar backup", "bot", bot.ID, "backup", rec.ID, "error", ferr.Error())
		}
		rec.Status, rec.Error, rec.Size = store.BackupFailed, msg, 0
		s.event(bot, rec.Kind, "failed", msg, 0)
		s.pruneFailed(bot.ID)
		slog.Warn("backup falhou", "bot", bot.ID, "backup", rec.ID, "error", msg)
		return rec, errors.New(msg)
	}

	s.event(bot, rec.Kind, "running", "Aguardando a vez para copiar…", 0)
	release, err := s.Jobs.Heavy(ctx, bot.NodeID)
	if err != nil {
		return fail(err)
	}
	defer release()
	s.event(bot, rec.Kind, "running", "Copiando os arquivos do bot…", 0)

	tctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	src, err := s.Hub.OpenTunnel(tctx, bot.NodeID, protocol.TunnelOpenReq{Kind: protocol.TunnelArchive, BotID: bot.ID})
	if err != nil {
		return fail(sourceErr(err))
	}
	defer src.CloseNow()
	args, _ := json.Marshal(protocol.StoreArgs{BackupID: rec.ID})
	dst, err := s.Hub.OpenTunnel(tctx, rec.NodeID, protocol.TunnelOpenReq{Kind: protocol.TunnelStorePut, BotID: bot.ID, Args: args})
	if err != nil {
		_ = tunnel.CloseErr(src, "a máquina de destino não abriu a conexão")
		return fail(holderErr(err))
	}
	defer dst.CloseNow()
	cleanup = true

	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var lastEvent time.Time
	progress := func(n int64) {
		t := time.Now()
		last.Store(t.UnixNano())
		if t.Sub(lastEvent) >= eventEvery {
			lastEvent = t
			s.event(bot, rec.Kind, "running", "Copiando os arquivos do bot…", n)
		}
	}
	stop := make(chan struct{})
	go s.watch(tctx, cancel, &last, stop)
	s.hook("pipe")
	n, err := tunnel.PipeProgress(tctx, src, dst, progress)
	close(stop)
	if err != nil {
		if errors.Is(context.Cause(tctx), errStalled) {
			err = errStalled
		}
		return fail(err)
	}

	s.event(bot, rec.Kind, "running", "Conferindo a cópia na máquina de destino…", n)
	cctx, ccancel := context.WithTimeout(ctx, s.confirmLimit())
	err = s.Hub.Call(cctx, rec.NodeID, protocol.TypeBackupConfirm,
		protocol.BackupConfirmReq{BotID: bot.ID, BackupID: rec.ID, Size: n}, nil)
	ccancel()
	if err != nil {
		return fail(holderErr(err))
	}
	s.hook("confirmed")
	if err := s.St.FinishBackup(rec.ID, n, ""); err != nil {
		slog.Error("falha ao registrar backup", "bot", bot.ID, "backup", rec.ID, "error", err.Error())
		msg := "Não foi possível registrar o backup no painel."
		s.event(bot, rec.Kind, "failed", msg, 0)
		rec.Status, rec.Error, rec.Size = store.BackupFailed, msg, 0
		return rec, errors.New(msg)
	}
	rec.Status, rec.Size, rec.Error = store.BackupOK, n, ""
	s.event(bot, rec.Kind, "done", "Backup concluído.", n)
	slog.Info("backup concluído", "bot", bot.ID, "backup", rec.ID, "node", rec.NodeID, "bytes", n)
	if err := s.Prune(ctx, bot.ID); err != nil {
		slog.Warn("falha ao apagar backups antigos", "bot", bot.ID, "error", err.Error())
	}
	return rec, nil
}

// watch cancels the transfer (cause errStalled) when no byte has moved for the stall limit.
func (s *Service) watch(ctx context.Context, cancel context.CancelCauseFunc, last *atomic.Int64, stop <-chan struct{}) {
	limit := s.stallLimit()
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

// msgOldHolder / msgOldTarget: the holder's or the target's agent is from before v0.3.
const (
	msgOldHolder = "Atualize o agente da máquina que guarda o backup para usar esta função."
	msgOldTarget = "Atualize o agente da máquina de destino para usar esta função."
)

func sourceErr(err error) error {
	switch {
	case errors.Is(err, hub.ErrNodeOffline):
		return ErrBotOffline
	case errors.Is(err, hub.ErrTimeout):
		return errors.New("A máquina do bot não respondeu a tempo.")
	case protocol.IsUnknownCommand(err.Error()):
		return errors.New(protocol.MsgOldAgent)
	}
	return err
}

func holderErr(err error) error {
	switch {
	case errors.Is(err, hub.ErrNodeOffline):
		return errors.New("A máquina que guarda o backup ficou offline.")
	case errors.Is(err, hub.ErrTimeout):
		return errors.New("A máquina que guarda o backup não respondeu a tempo.")
	case protocol.IsUnknownCommand(err.Error()):
		return errors.New(msgOldHolder)
	}
	return err
}

// tooOld reports whether nodeID is online with an agent from before v0.3 (no backups).
func (s *Service) tooOld(nodeID string) bool {
	if !s.isOnline(nodeID) {
		return false
	}
	if s.caps != nil {
		return !s.caps(nodeID, protocol.CapBackups)
	}
	return !s.Hub.Supports(nodeID, protocol.CapBackups)
}

// message is the pt-BR text recorded for a failed backup.
func message(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "A operação foi cancelada."
	case errors.Is(err, context.DeadlineExceeded):
		return "Tempo esgotado."
	}
	return err.Error()
}

// deleteOnHolder asks the holder to remove backups, best effort (errors are only logged).
func (s *Service) deleteOnHolder(nodeID string, req protocol.BackupDeleteReq) {
	if nodeID == "" || !s.isOnline(nodeID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if err := s.Hub.Call(ctx, nodeID, protocol.TypeBackupDelete, req, nil); err != nil {
		slog.Warn("falha ao apagar cópia incompleta", "node", nodeID, "bot", req.BotID, "error", err.Error())
	}
}

// Prune applies the retention of a bot's backups: the newest 7 auto, 5 manual and 1
// seguranca successful backups stay; older ones are removed from their holders (or marked
// deleting while the holder is offline). Only the newest 3 failed attempts stay listed; older
// ones go through the holder too (a put that ended but was never confirmed leaves a file).
// Protected backups (being restored or downloaded) are never removed.
func (s *Service) Prune(ctx context.Context, botID string) error {
	list, err := s.St.ListBackups(botID)
	if err != nil {
		return err
	}
	count := map[string]int{}
	failed := 0
	var drop []store.Backup
	for _, b := range list {
		switch b.Status {
		case store.BackupOK:
			count[b.Kind]++
			limit, ok := keep[b.Kind]
			if !ok {
				limit = keep[store.BackupManual]
			}
			if count[b.Kind] > limit && !s.isProtected(b.ID) {
				drop = append(drop, b)
			}
		case store.BackupFailed:
			failed++
			if failed > keepFailed && !s.isProtected(b.ID) {
				drop = append(drop, b)
			}
		}
	}
	_, err = s.remove(ctx, botID, drop)
	return err
}

func (s *Service) pruneFailed(botID string) {
	if err := s.Prune(context.Background(), botID); err != nil {
		slog.Warn("falha ao apagar backups antigos", "bot", botID, "error", err.Error())
	}
}

// remove deletes backups from their holders and forgets them. A holder that is offline (or
// fails the request) gets its backups marked deleting instead; they are removed when it
// connects again. It returns how many are left pending.
func (s *Service) remove(ctx context.Context, botID string, list []store.Backup) (pending int, err error) {
	byNode := map[string][]string{}
	var order []string
	for _, b := range list {
		if _, ok := byNode[b.NodeID]; !ok {
			order = append(order, b.NodeID)
		}
		byNode[b.NodeID] = append(byNode[b.NodeID], b.ID)
	}
	for _, nodeID := range order {
		ids := byNode[nodeID]
		gone := nodeID == "" // nothing was ever stored
		if !gone && s.isOnline(nodeID) {
			cerr := s.Hub.Call(ctx, nodeID, protocol.TypeBackupDelete, protocol.BackupDeleteReq{BotID: botID, BackupIDs: ids}, nil)
			if cerr != nil {
				slog.Warn("falha ao apagar backups", "node", nodeID, "bot", botID, "error", cerr.Error())
			}
			gone = cerr == nil
		}
		for _, id := range ids {
			if gone {
				err = s.St.DeleteBackupRecord(id)
			} else {
				err = s.St.MarkBackupDeleting(id)
				pending++
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return pending, err
			}
			err = nil
		}
	}
	return pending, nil
}

// get returns the bot's backup id (ErrNotFound when absent, deleting or another bot's).
func (s *Service) get(botID, backupID string) (store.Backup, error) {
	if !protocol.ValidBackupID(backupID) {
		return store.Backup{}, ErrNotFound
	}
	b, err := s.St.GetBackup(backupID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (b.BotID != botID || b.Status == store.BackupDeleting)) {
		return store.Backup{}, ErrNotFound
	}
	return b, err
}

// Delete removes one backup of the bot. pending is true when its holder is offline: the
// backup is then marked deleting and removed when the holder connects again.
func (s *Service) Delete(ctx context.Context, botID, backupID string) (pending bool, err error) {
	b, err := s.get(botID, backupID)
	if err != nil {
		return false, err
	}
	if b.Status == store.BackupRunning {
		return false, ErrRunning
	}
	if s.isProtected(b.ID) {
		return false, ErrInUse
	}
	unlock, ok := s.Jobs.TryLock(botID, "backup")
	if !ok {
		return false, ErrBusy
	}
	defer unlock()
	n, err := s.remove(ctx, botID, []store.Backup{b})
	return n > 0, err
}

// DeleteAllForBot removes every backup of a bot (the bot is being deleted). Holders that are
// offline get the bot's backups marked deleting. A protected backup (being downloaded) is
// not removed now: it is marked deleting too, and its holder drops it (with every other copy
// of the gone bot) when it next connects. The caller holds the bot's job lock or the bot is
// already gone.
func (s *Service) DeleteAllForBot(ctx context.Context, botID string) error {
	list, err := s.St.ListBackups(botID)
	if err != nil {
		return err
	}
	byNode := map[string][]store.Backup{}
	for _, b := range list {
		byNode[b.NodeID] = append(byNode[b.NodeID], b)
	}
	for nodeID, bs := range byNode {
		var free, held []store.Backup
		for _, b := range bs {
			if s.isProtected(b.ID) {
				held = append(held, b)
			} else {
				free = append(free, b)
			}
		}
		gone := nodeID == ""
		if !gone && s.isOnline(nodeID) && len(free) > 0 {
			req := protocol.BackupDeleteReq{BotID: botID, All: true}
			if len(held) > 0 {
				req = protocol.BackupDeleteReq{BotID: botID}
				for _, b := range free {
					req.BackupIDs = append(req.BackupIDs, b.ID)
				}
			}
			cerr := s.Hub.Call(ctx, nodeID, protocol.TypeBackupDelete, req, nil)
			if cerr != nil {
				slog.Warn("falha ao apagar backups do bot", "node", nodeID, "bot", botID, "error", cerr.Error())
			}
			gone = cerr == nil
		}
		for _, b := range free {
			if gone {
				err = s.St.DeleteBackupRecord(b.ID)
			} else {
				err = s.St.MarkBackupDeleting(b.ID)
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		for _, b := range held {
			if nodeID == "" {
				err = s.St.DeleteBackupRecord(b.ID)
			} else {
				err = s.St.MarkBackupDeleting(b.ID)
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// Get returns one backup of the bot (ErrNotFound when absent or being deleted).
func (s *Service) Get(botID, backupID string) (store.Backup, error) { return s.get(botID, backupID) }

// Download streams a successful backup from its holder into w (constant memory). Nothing is
// written to w when it fails before the first byte (ErrNotFound, ErrNotReady,
// ErrUnavailable, or the holder's message).
func (s *Service) Download(ctx context.Context, botID, backupID string, w io.Writer) error {
	b, err := s.get(botID, backupID)
	if err != nil {
		return err
	}
	if b.Status != store.BackupOK {
		return ErrNotReady
	}
	if !s.isOnline(b.NodeID) {
		return ErrUnavailable
	}
	release := s.Protect(b.ID) // retention must not delete it while it streams
	defer release()
	args, _ := json.Marshal(protocol.StoreArgs{BackupID: b.ID})
	c, err := s.Hub.OpenTunnel(ctx, b.NodeID, protocol.TunnelOpenReq{Kind: protocol.TunnelStoreGet, BotID: botID, Args: args})
	if errors.Is(err, hub.ErrNodeOffline) {
		return ErrUnavailable
	}
	if err != nil {
		return holderErr(err)
	}
	defer c.CloseNow()
	r := tunnel.NewReader(ctx, c)
	buf := make([]byte, copyBuffer)
	for {
		nr, rerr := r.Read(buf)
		if nr > 0 {
			if _, werr := w.Write(buf[:nr]); werr != nil {
				_ = tunnel.CloseErr(c, "o download foi interrompido")
				return werr
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}
