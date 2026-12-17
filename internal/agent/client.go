package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
)

const (
	statusEvery     = 5 * time.Second  // status watcher interval while metrics are subscribed
	statusIdleEvery = 30 * time.Second // … and otherwise (R29)
	readLimit       = 4 << 20
	pingEvery       = 30 * time.Second
	queueSize       = 1024
	sendBlockMax    = 5 * time.Second
	metricsEvery    = 5 * time.Second
	maxZipBytes     = 110 << 20
	fetchTimeout    = 15 * time.Minute
	backoffMin      = time.Second
	backoffMax      = 30 * time.Second
	backoffResetAt  = 60 * time.Second
)

// Ops is the set of bot operations the panel can request (implemented by *Deployer).
type Ops interface {
	PrepareDeploy(req protocol.DeployReq) (run func(ctx context.Context) error, err error)
	Status(id string) protocol.BotStatus
	PreviewUpdate(ctx context.Context, botID string, zipFiles []string) (protocol.PreviewUpdateResp, error)
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
	Restart(ctx context.Context, id string) error
	PrepareRestore(id string) (run func(ctx context.Context) error, err error)
	AppendInstallLog(id, line string)
	Delete(ctx context.Context, id string) error
	SetEnv(ctx context.Context, id string, env map[string]string) error
	SetConfig(ctx context.Context, spec protocol.BotSpec) error
	States(ctx context.Context) []protocol.BotState
	PollStatuses(report func([]protocol.BotState)) error
}

// Config is the agent's on-disk configuration.
type Config struct {
	PanelURL string `json:"panelUrl"`
	Token    string `json:"token"`
}

// LoadConfig reads and validates the agent config file.
func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, fmt.Errorf("não foi possível ler a configuração: %w", err)
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("configuração inválida: %w", err)
	}
	if c.PanelURL == "" || c.Token == "" {
		return c, errors.New("configuração incompleta: panelUrl e token são obrigatórios")
	}
	return c, nil
}

// Client keeps the agent connected to the panel.
type Client struct {
	PanelURL, Token, Version string
	Ops                      Ops
	Metrics                  *Collector
	Logs                     *LogManager
	HelloInfo                func() protocol.Hello
	// StatusEvery / StatusIdleEvery are the status watcher's intervals while metrics are
	// subscribed / otherwise (defaults 5 s / 30 s).
	StatusEvery, StatusIdleEvery time.Duration

	mu     sync.Mutex
	cur    *session
	runCtx context.Context

	// Store holds the backups this machine keeps for other machines' bots (ServeBackups).
	Store *BackupStore
	// PanelStore holds the backups of the panel this machine keeps (ServePanelBackups).
	PanelStore *PanelStore

	tunMu   sync.Mutex
	tunnels map[string]TunnelHandler // kind → handler (HandleTunnel)
	tunSem  chan struct{}            // bounds concurrent tunnels
	tcpSem  chan struct{}            // bounds concurrent tcp (bot site) tunnels
	tcpLog  logLimiter               // tcp tunnel failures: at most one log line per bot a minute

	restores restoreTracker // outcomes of restore tunnels, for restore.confirm
	files    *Deployer      // serves bot.fs (ServeFiles); guarded by mu
}

// baseURL validates PanelURL (https only; plain http only for loopback) and returns it without a trailing slash.
func (c *Client) baseURL() (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(c.PanelURL, "/"))
	if err != nil || u.Host == "" {
		return nil, errors.New("URL do painel inválida")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"):
	default:
		return nil, errors.New("a URL do painel deve usar https://")
	}
	return u, nil
}

func (c *Client) wsURL() (string, error) {
	u, err := c.baseURL()
	if err != nil {
		return "", err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	return u.String() + "/api/agent/ws", nil
}

// Run connects to the panel and serves until ctx is cancelled, reconnecting with backoff.
func (c *Client) Run(ctx context.Context) error {
	wsurl, err := c.wsURL()
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.runCtx = ctx
	c.mu.Unlock()
	delay := backoffMin
	for {
		start := time.Now()
		err := c.connectOnce(ctx, wsurl)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) >= backoffResetAt {
			delay = backoffMin
		}
		slog.Warn("conexão com o painel encerrada", "error", errText(err), "retry_in", delay.String())
		jitter := 0.8 + 0.4*rand.Float64()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(float64(delay) * jitter)):
		}
		if delay *= 2; delay > backoffMax {
			delay = backoffMax
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// session is one panel connection. Ownership: out is drained only by writer; mu guards the
// metrics state; statusMu guards last, the status the panel was last sent for each bot in
// this session (seeded from the hello snapshot, updated on every enqueued bot.status).
type session struct {
	c      *Client
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	out    chan protocol.Envelope
	kick   chan struct{} // wakes the status watcher (metrics just turned on)

	mu        sync.Mutex
	ticker    context.CancelFunc // metrics loop
	metricsOn bool

	statusMu sync.Mutex
	last     map[string]protocol.BotStatus
}

func (c *Client) connectOnce(ctx context.Context, wsurl string) error {
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dctx, wsurl, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.Token}},
	})
	dcancel()
	if err != nil {
		return err
	}
	conn.SetReadLimit(readLimit)
	sctx, cancel := context.WithCancel(ctx)
	s := &session{c: c, conn: conn, ctx: sctx, cancel: cancel, out: make(chan protocol.Envelope, queueSize),
		kick: make(chan struct{}, 1), last: map[string]protocol.BotStatus{}}
	defer func() {
		cancel()
		c.mu.Lock()
		if c.cur == s {
			c.cur = nil
		}
		c.mu.Unlock()
		s.stopMetrics()
		if c.Logs != nil {
			c.Logs.UnsubscribeAll()
		}
		_ = conn.CloseNow()
	}()

	// Become the current session before taking the snapshot, so an event emitted while it
	// is taken is queued (sent right after the hello) instead of lost. The writer starts only
	// after the hello is written, so the hello is always the first frame.
	c.mu.Lock()
	c.cur = s
	c.mu.Unlock()
	var hello protocol.Hello
	if c.HelloInfo != nil {
		hello = c.HelloInfo()
	}
	hello.AgentVersion = c.Version
	hello.Caps = protocol.AgentCaps()
	if hello.Bots == nil {
		hello.Bots = []protocol.BotState{}
	}
	s.statusMu.Lock()
	for _, b := range hello.Bots {
		if _, queued := s.last[b.ID]; !queued { // a queued event reaches the panel after the hello
			s.last[b.ID] = b.Status
		}
	}
	s.statusMu.Unlock()
	env, err := protocol.NewEnvelope("", protocol.TypeHello, hello)
	if err != nil {
		return err
	}
	if err := writeEnv(sctx, conn, env); err != nil {
		return err
	}
	slog.Info("conectado ao painel")

	go s.writer()
	go s.pinger()
	go s.watchStatus()
	return s.reader()
}

func writeEnv(ctx context.Context, conn *websocket.Conn, env protocol.Envelope) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func (s *session) writer() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case env := <-s.out:
			if err := writeEnv(s.ctx, s.conn, env); err != nil {
				slog.Warn("falha ao enviar ao painel", "error", err.Error())
				s.cancel()
				_ = s.conn.CloseNow()
				return
			}
		}
	}
}

func (s *session) pinger() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
			err := s.conn.Ping(pctx)
			cancel()
			if err != nil {
				slog.Warn("ping ao painel falhou", "error", err.Error())
				s.cancel()
				_ = s.conn.CloseNow()
				return
			}
		}
	}
}

// send enqueues env. Replies and bot.status are reliable (block up to 5 s); the rest are
// dropped when the queue is full. Every enqueued bot.status is recorded in s.last.
func (s *session) send(env protocol.Envelope) {
	switch env.Type {
	case protocol.TypeBotStatus:
		var st protocol.BotState
		if env.Decode(&st) != nil {
			return
		}
		s.statusMu.Lock()
		if s.enqueueReliable(env) {
			s.last[st.ID] = st.Status
		}
		s.statusMu.Unlock()
	case protocol.TypeReply:
		s.enqueueReliable(env)
	default:
		select {
		case s.out <- env:
		default:
		}
	}
}

func (s *session) enqueueReliable(env protocol.Envelope) bool {
	t := time.NewTimer(sendBlockMax)
	defer t.Stop()
	select {
	case s.out <- env:
		return true
	case <-s.ctx.Done():
	case <-t.C:
		slog.Warn("fila de envio cheia; mensagem descartada", "type", env.Type)
	}
	return false
}

// reportStatuses sends the watcher's samples that differ from what the panel was last told.
func (s *session) reportStatuses(states []protocol.BotState) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	for _, st := range states {
		if last, ok := s.last[st.ID]; ok && last == st.Status {
			continue
		}
		env, err := protocol.NewEnvelope("", protocol.TypeBotStatus, st)
		if err == nil && s.enqueueReliable(env) {
			s.last[st.ID] = st.Status
		}
	}
}

func (s *session) statusInterval() time.Duration {
	s.mu.Lock()
	on := s.metricsOn
	s.mu.Unlock()
	if on {
		if s.c.StatusEvery > 0 {
			return s.c.StatusEvery
		}
		return statusEvery
	}
	if s.c.StatusIdleEvery > 0 {
		return s.c.StatusIdleEvery
	}
	return statusIdleEvery
}

// watchStatus polls every bot's status (one systemctl call per tick) and reports changes,
// so crashes, OOM kills and start-limit failures reach the panel (R29).
func (s *session) watchStatus() {
	ops := s.c.Ops
	if ops == nil {
		return
	}
	for {
		t := time.NewTimer(s.statusInterval())
		select {
		case <-s.ctx.Done():
			t.Stop()
			return
		case <-s.kick:
			t.Stop()
		case <-t.C:
		}
		if err := ops.PollStatuses(s.reportStatuses); err != nil && s.ctx.Err() == nil {
			slog.Warn("falha ao ler o status dos bots", "error", err.Error())
		}
	}
}

// Emit enqueues an event for the panel; it is dropped while disconnected. Safe for concurrent use.
func (c *Client) Emit(env protocol.Envelope) {
	c.mu.Lock()
	s := c.cur
	c.mu.Unlock()
	if s != nil {
		s.send(env)
	}
}

func (s *session) reader() error {
	for {
		_, data, err := s.conn.Read(s.ctx)
		if err != nil {
			return err
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			s.reply("", nil, errors.New("requisição inválida"))
			continue
		}
		if inlineCommand(env.Type) {
			s.dispatch(env) // keeps subscribe/unsubscribe in the order the panel sent them (M1)
		} else {
			go s.dispatch(env)
		}
	}
}

// inlineCommand reports whether typ is handled in the reader itself. Only cheap commands
// qualify: they register or cancel state and never block on a child process.
func inlineCommand(typ string) bool {
	switch typ {
	case protocol.TypeLogsSub, protocol.TypeLogsUnsub, protocol.TypeMetricsSub, protocol.TypeMetricsUnsub:
		return true
	}
	return false
}

func (s *session) reply(id string, payload any, err error) {
	env := protocol.Envelope{ID: id, Type: protocol.TypeReply}
	if err != nil {
		env.Error = err.Error()
	} else if payload != nil {
		if raw, merr := json.Marshal(payload); merr == nil {
			env.Payload = raw
		}
	}
	s.send(env)
}

func (s *session) dispatch(env protocol.Envelope) {
	if !protocol.IsAgentCommand(env.Type) {
		s.reply(env.ID, nil, errors.New("comando desconhecido"))
		return
	}
	payload, err := s.c.handle(s, env)
	s.reply(env.ID, payload, err)
}

var errBadRequest = errors.New("requisição inválida")

// envWriter is implemented by Ops that can rewrite a bot's env file without restarting it
// (set-env with noRestart).
type envWriter interface {
	WriteEnv(ctx context.Context, id string, env map[string]string) error
}

func (c *Client) handle(s *session, env protocol.Envelope) (any, error) {
	switch env.Type { // tunnels and the backup store don't need Ops
	case protocol.TypeTunnelOpen:
		return c.openTunnel(env)
	case protocol.TypeBackupDelete, protocol.TypeBackupConfirm:
		return c.handleBackupCmd(s.ctx, env)
	case protocol.TypeRestoreConfirm:
		return c.handleRestoreConfirm(s.ctx, env)
	case protocol.TypePanelBackupConfirm:
		return c.handlePanelConfirm(s.ctx, env)
	case protocol.TypeFS:
		return c.handleFS(s.ctx, env)
	}
	ctx := s.ctx
	ops := c.Ops
	if ops == nil {
		return nil, errors.New("agente não configurado")
	}
	var ref protocol.BotRef
	switch env.Type {
	case protocol.TypeDeploy:
		var req protocol.DeployReq
		if env.Decode(&req) != nil {
			return nil, errBadRequest
		}
		run, err := ops.PrepareDeploy(req)
		if err != nil {
			return nil, err
		}
		go c.runBackground(c.backgroundCtx(), ops, req.Spec.ID, run)
		return struct{}{}, nil
	case protocol.TypePreviewUpdate:
		var req protocol.PreviewUpdateReq
		if env.Decode(&req) != nil {
			return nil, errBadRequest
		}
		return ops.PreviewUpdate(ctx, req.BotID, req.ZipFiles)
	case protocol.TypeSetEnv:
		var req protocol.SetEnvReq
		if env.Decode(&req) != nil {
			return nil, errBadRequest
		}
		if w, ok := ops.(envWriter); ok && req.NoRestart {
			return nil, w.WriteEnv(ctx, req.BotID, req.Env)
		}
		return nil, ops.SetEnv(ctx, req.BotID, req.Env)
	case protocol.TypeSetConfig:
		var req protocol.SetConfigReq
		if env.Decode(&req) != nil {
			return nil, errBadRequest
		}
		return nil, ops.SetConfig(ctx, req.Spec)
	case protocol.TypeMetricsSub:
		s.startMetrics()
		return nil, nil
	case protocol.TypeMetricsUnsub:
		s.stopMetrics()
		return nil, nil
	}
	// remaining commands take a BotRef
	if env.Decode(&ref) != nil {
		return nil, errBadRequest
	}
	switch env.Type {
	case protocol.TypeStart:
		return nil, ops.Start(ctx, ref.BotID)
	case protocol.TypeStop:
		return nil, ops.Stop(ctx, ref.BotID)
	case protocol.TypeRestart:
		return nil, ops.Restart(ctx, ref.BotID)
	case protocol.TypeRestore: // two-phase like deploy (R30)
		run, err := ops.PrepareRestore(ref.BotID)
		if err != nil {
			return nil, err
		}
		go c.runBackground(c.backgroundCtx(), ops, ref.BotID, run)
		return struct{}{}, nil
	case protocol.TypeDelete:
		return nil, ops.Delete(ctx, ref.BotID)
	case protocol.TypeLogsSub:
		if c.Logs != nil && protocol.ValidBotID(ref.BotID) {
			c.Logs.Subscribe(ref.BotID)
			// teardown cancels s.ctx before UnsubscribeAll; undo a subscribe that raced it
			if s.ctx.Err() != nil {
				c.Logs.Unsubscribe(ref.BotID)
			}
		}
		return nil, nil
	case protocol.TypeLogsUnsub:
		if c.Logs != nil && protocol.ValidBotID(ref.BotID) {
			c.Logs.Unsubscribe(ref.BotID)
		}
		return nil, nil
	}
	return nil, errors.New("comando desconhecido")
}

// backgroundCtx is the agent's run context: long operations (deploy, restore) outlive the
// panel session that requested them.
func (c *Client) backgroundCtx() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runCtx == nil {
		return context.Background()
	}
	return c.runCtx
}

// runBackground runs a prepared deploy or restore and surfaces any failure to the panel:
// an "Erro:" install line (also written to install.log) and the bot's status (R12, R30).
func (c *Client) runBackground(ctx context.Context, ops Ops, id string, run func(context.Context) error) {
	if err := run(ctx); err != nil {
		c.reportFailure(ops, id, err)
	}
}

// reportFailure surfaces a failed background operation to the panel: an "Erro:" install line
// (also written to install.log) and the bot's status (R12, R30).
func (c *Client) reportFailure(ops Ops, id string, err error) {
	slog.Error("operação falhou", "bot", id, "error", err.Error())
	line := "Erro: " + err.Error()
	ops.AppendInstallLog(id, line)
	if env, e := protocol.NewEnvelope("", protocol.TypeLog, protocol.LogLine{
		BotID: id, Source: "install", Line: line, Time: time.Now().UnixMilli(),
	}); e == nil {
		c.Emit(env)
	}
	st := ops.Status(id)
	if st == protocol.StatusMissing {
		st = protocol.StatusInstallFailed
	}
	if env, e := protocol.NewEnvelope("", protocol.TypeBotStatus, protocol.BotState{ID: id, Status: st}); e == nil {
		c.Emit(env)
	}
}

func (s *session) startMetrics() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.metricsOn {
		s.metricsOn = true
		select { // poll statuses now, then at the fast interval
		case s.kick <- struct{}{}:
		default:
		}
	}
	if s.c.Metrics == nil || s.ticker != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.ticker = cancel
	go func() {
		t := time.NewTicker(metricsEvery)
		defer t.Stop()
		for {
			if m, err := s.c.Metrics.Sample(time.Now()); err == nil {
				if env, err := protocol.NewEnvelope("", protocol.TypeMetrics, m); err == nil {
					s.send(env)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (s *session) stopMetrics() {
	s.mu.Lock()
	s.metricsOn = false
	if s.ticker != nil {
		s.ticker()
		s.ticker = nil
	}
	s.mu.Unlock()
}

var versionIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Fetch downloads a zip of botID from the panel into a temp file: the stored version versionID,
// or the current one when it is empty.
func (c *Client) Fetch(ctx context.Context, botID, versionID string) (string, func(), error) {
	if !protocol.ValidBotID(botID) {
		return "", nil, fmt.Errorf("id de bot inválido: %q", botID)
	}
	if versionID != "" && !versionIDRe.MatchString(versionID) {
		return "", nil, fmt.Errorf("id de versão inválido: %q", versionID)
	}
	u, err := c.baseURL()
	if err != nil {
		return "", nil, err
	}
	target := u.String() + "/api/agent/download/" + botID
	if versionID != "" {
		target += "?version=" + versionID
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := (&http.Client{Timeout: fetchTimeout}).Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("falha ao baixar o zip do painel: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("o painel recusou o download do zip (HTTP %d)", resp.StatusCode)
	}
	f, err := os.CreateTemp("", "litehost-zip-*.zip")
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	_ = f.Chmod(0o600)
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxZipBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("falha ao baixar o zip do painel: %w", err)
	}
	if n > maxZipBytes {
		cleanup()
		return "", nil, errors.New("o zip excede o limite de 110 MB")
	}
	return name, cleanup, nil
}
