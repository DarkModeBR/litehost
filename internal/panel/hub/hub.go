// Package hub keeps the agents' WebSocket connections: it authenticates agents, correlates
// panel→agent requests with their replies, reconciles bot statuses from each agent's hello
// and fans agent events out to the browsers (browser.go).
//
// Concurrency model: every map lives under Hub.mu. Each connection has exactly one reader
// goroutine (the HTTP handler), one writer goroutine draining a buffered channel (so writes
// to a websocket are never concurrent) and one pinger. Under Hub.mu the hub only does map
// work and non-blocking channel sends; DB calls and network writes happen outside it.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

const (
	agentReadLimit = 4 << 20
	agentQueue     = 256
	pingEvery      = 30 * time.Second
	pingTimeout    = 10 * time.Second
	writeTimeout   = 15 * time.Second
	helloTimeout   = 15 * time.Second
	callTimeout    = 30 * time.Second
	installLogMax  = 500
	maxLogLine     = 8 << 10 // same cap as the agent's; not trusted to it
	ownCacheTTL    = 30 * time.Second
	ownCacheMax    = 1024
	orphanTimeout  = 2 * time.Minute // bot.delete of a tombstoned copy (RemoveAll can be slow)
)

// ErrNodeOffline is returned by Call when the node has no live connection (or loses it).
var ErrNodeOffline = errors.New("A máquina está offline.")

// ErrTimeout is returned by Call when the agent does not answer before the deadline.
var ErrTimeout = errors.New("A máquina não respondeu a tempo.")

// Event is what browsers receive. Types: "bot.status", "node.status", "node.updated" (node data changed; refetch GET /api/nodes), "bot.job", "panel.backup" (progress of the panel's own backup: Phase, Message, Bytes), "metrics", "log".
type Event struct {
	Type    string             `json:"type"`
	NodeID  string             `json:"nodeId,omitempty"`
	BotID   string             `json:"botId,omitempty"`
	Status  protocol.BotStatus `json:"status,omitempty"`
	Online  *bool              `json:"online,omitempty"`
	Metrics *protocol.Metrics  `json:"metrics,omitempty"`
	Log     *protocol.LogLine  `json:"log,omitempty"`
	// "bot.job" (progress of a long bot operation): Job is backup|restore|move|rollback, Phase
	// running|done|failed, Message a pt-BR note, Bytes the bytes moved so far.
	Job     string `json:"job,omitempty"`
	Phase   string `json:"phase,omitempty"`
	Message string `json:"message,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

type ownEntry struct {
	ok  bool
	at  time.Time
	gen uint64 // Hub.ownGen when cached; RehomeBot bumps it to void every cached answer
}

type agentConn struct {
	nodeID string
	gen    uint64 // accept order: a later connection for the node wins
	conn   *websocket.Conn
	ctx    context.Context // cancelled on teardown; Done() means "connection gone"
	cancel context.CancelFunc
	out    chan protocol.Envelope
	owned  map[string]ownEntry // bot ownership cache; reader goroutine only
	caps   map[string]bool     // the hello's capabilities; set before register, read-only after
}

type pendingCall struct {
	ac *agentConn
	ch chan protocol.Envelope // buffered 1; only the goroutine that removed the entry sends
}

type ring struct {
	buf   []protocol.LogLine
	start int
}

func (r *ring) add(l protocol.LogLine) {
	if len(r.buf) < installLogMax {
		r.buf = append(r.buf, l)
		return
	}
	r.buf[r.start] = l
	r.start = (r.start + 1) % installLogMax
}

func (r *ring) lines() []protocol.LogLine {
	out := make([]protocol.LogLine, 0, len(r.buf))
	out = append(out, r.buf[r.start:]...)
	return append(out, r.buf[:r.start]...)
}

// Hub is the panel side of the agent and browser WebSockets.
type Hub struct {
	st     *store.Store
	origin string
	seq    atomic.Uint64

	mu          sync.Mutex
	agents      map[string]*agentConn   // nodeID → live connection
	pending     map[string]*pendingCall // request ID → waiting Call
	browsers    map[*browserConn]struct{}
	logSubs     map[string]*logSub // botID → browsers following its log
	installLogs map[string]*ring   // botID → last install log lines
	metrics     map[string]protocol.Metrics
	tunnels     map[string]*pendingTunnel // tunnel ID → waiting OpenTunnel
	jobs        *jobs.Jobs                // per-bot job lock (SetJobs); nil → no tombstone cleanup
	ownGen      atomic.Uint64             // bumped by RehomeBot: agents' ownership caches are void

	tunnelTimeout time.Duration
}

// New returns a hub. browserOrigin is the exact Origin browsers must send to ServeBrowser.
func New(st *store.Store, browserOrigin string) *Hub {
	return &Hub{
		st:          st,
		origin:      browserOrigin,
		agents:      map[string]*agentConn{},
		pending:     map[string]*pendingCall{},
		browsers:    map[*browserConn]struct{}{},
		logSubs:     map[string]*logSub{},
		installLogs: map[string]*ring{},
		metrics:     map[string]protocol.Metrics{},
		tunnels:     map[string]*pendingTunnel{},

		tunnelTimeout: tunnelTimeout,
	}
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	b, _ := json.Marshal(map[string]string{"error": msg})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

// ServeAgent authenticates an agent by its bearer token and serves its connection.
// A new connection for a node replaces (closes) the previous one.
func (h *Hub) ServeAgent(w http.ResponseWriter, r *http.Request) {
	node, ok := h.authAgent(w, r)
	if !ok {
		return
	}
	conn, err := websocket.Accept(w, r, nil) // agents send no Origin; a browser Origin is still checked
	if err != nil {
		return
	}
	conn.SetReadLimit(agentReadLimit)
	ctx, cancel := context.WithCancel(context.Background())
	ac := &agentConn{nodeID: node.ID, gen: h.seq.Add(1), conn: conn, ctx: ctx, cancel: cancel,
		out: make(chan protocol.Envelope, agentQueue), owned: map[string]ownEntry{}}
	defer h.agentGone(ac)

	hello, err := readHello(ctx, conn)
	if err != nil {
		slog.Warn("agente não enviou hello", "node", node.ID, "error", err.Error())
		_ = conn.Close(websocket.StatusPolicyViolation, "hello esperado")
		return
	}
	ac.caps = make(map[string]bool, len(hello.Caps))
	for _, c := range hello.Caps {
		ac.caps[c] = true
	}
	go h.agentWriter(ac)
	go pinger(ctx, cancel, conn)

	if h.superseded(ac) { // don't let an older connection's hello overwrite newer statuses
		_ = conn.Close(websocket.StatusPolicyViolation, "conexão substituída")
		return
	}
	statuses := h.reconcile(node.ID, hello)
	if !h.register(ac) {
		return // a newer connection for this node already registered
	}
	slog.Info("agente conectado", "node", node.ID, "version", hello.AgentVersion)
	online := true
	if ip := auth.ClientIP(r); ip != node.IP { // RemoteAddr only; proxy headers are never trusted
		if err := h.st.SetNodeIP(node.ID, ip); err != nil {
			slog.Warn("falha ao salvar o IP da máquina", "node", node.ID, "error", err.Error())
		} else {
			h.Broadcast(Event{Type: "node.updated", NodeID: node.ID})
		}
	}
	h.Broadcast(Event{Type: "node.status", NodeID: node.ID, Online: &online})
	for _, ev := range statuses {
		h.Broadcast(ev)
	}
	go h.flushDeletingBackups(ac.ctx, node.ID)
	go h.cleanTombstones(ac.ctx, node.ID, hello)
	h.agentReader(ac)
}

// SetJobs gives the hub the per-bot job lock shared with the API. The tombstone cleanup only
// runs with it: it must never race a move or restore that is creating the bot on a machine.
func (h *Hub) SetJobs(j *jobs.Jobs) {
	h.mu.Lock()
	h.jobs = j
	h.mu.Unlock()
}

// cleanTombstones deletes from a machine that just connected the bot copies the panel marked
// for deletion there (store tombstones: a bot deleted, moved or restored elsewhere while the
// machine could not be told, or a half-made copy a failed move left). A tombstone is cleared
// once the delete succeeds and kept otherwise, for the next connection. A bot with a job
// running (a move or restore may be creating it here) is skipped for now, and one that lives
// on this machine again only loses its tombstone. Bots the machine reports that the panel
// does not place there and never tombstoned (e.g. after the panel's database was restored
// from an older copy) are left alone and only logged.
func (h *Hub) cleanTombstones(ctx context.Context, nodeID string, hello protocol.Hello) {
	h.mu.Lock()
	j := h.jobs
	h.mu.Unlock()
	if j == nil {
		return
	}
	ids, err := h.st.ListTombstones(nodeID)
	if err != nil {
		slog.Warn("falha ao listar bots a remover da máquina", "node", nodeID, "error", err.Error())
		return
	}
	tomb := make(map[string]bool, len(ids))
	for _, id := range ids {
		tomb[id] = true
	}
	for _, b := range hello.Bots {
		if !protocol.ValidBotID(b.ID) || tomb[b.ID] {
			continue
		}
		bot, err := h.st.GetBot(b.ID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			slog.Warn("máquina tem um bot que o painel não conhece; deixado como está", "node", nodeID, "bot", b.ID)
		case err == nil && bot.NodeID != nodeID:
			slog.Warn("máquina tem uma cópia de um bot de outra máquina; deixada como está", "node", nodeID, "bot", b.ID, "owner", bot.NodeID)
		}
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		h.cleanTombstone(ctx, j, nodeID, id)
	}
}

func (h *Hub) cleanTombstone(ctx context.Context, j *jobs.Jobs, nodeID, botID string) {
	unlock, ok := j.TryLock(botID, "cleanup") // held while deciding and deleting
	if !ok {
		slog.Info("bot a remover da máquina tem operação em andamento; limpeza adiada", "node", nodeID, "bot", botID)
		return
	}
	defer unlock()
	b, err := h.st.GetBot(botID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		slog.Warn("falha ao consultar bot para limpeza", "node", nodeID, "bot", botID, "error", err.Error())
		return
	case b.NodeID == nodeID: // it lives here again (moved or restored back)
		if err := h.st.DeleteTombstone(botID, nodeID); err != nil {
			slog.Warn("falha ao apagar marca de remoção", "node", nodeID, "bot", botID, "error", err.Error())
		}
		return
	}
	slog.Info("removendo da máquina a cópia antiga do bot", "node", nodeID, "bot", botID)
	cctx, cancel := context.WithTimeout(ctx, orphanTimeout)
	defer cancel()
	if err := h.Call(cctx, nodeID, protocol.TypeDelete, protocol.BotRef{BotID: botID}, nil); err != nil {
		if err.Error() != protocol.MsgBotNotFound {
			slog.Warn("falha ao remover a cópia antiga do bot; nova tentativa quando a máquina reconectar",
				"node", nodeID, "bot", botID, "error", err.Error())
			return
		}
		// The agent's not-found answer: the copy is already gone (e.g. the machine was
		// reinstalled), which is what the tombstone asked for.
		slog.Info("a máquina já não tem a cópia antiga do bot", "node", nodeID, "bot", botID)
	}
	if err := h.st.DeleteTombstone(botID, nodeID); err != nil {
		slog.Warn("falha ao apagar marca de remoção", "node", nodeID, "bot", botID, "error", err.Error())
	}
}

// RehomeBot tells the hub that botID now lives on newNode (a move or a restore elsewhere,
// right after the store switched it): the browsers following its log are moved to the new
// machine's agent (logs.unsubscribe on the old one, logs.subscribe on the new one), and every
// agent's cached ownership answer is voided, so the new machine's events are accepted and the
// old one's refused from now on.
func (h *Hub) RehomeBot(botID, newNode string) {
	h.ownGen.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	ls := h.logSubs[botID]
	if ls == nil || ls.nodeID == newNode {
		return
	}
	if ac := h.agents[ls.nodeID]; ac != nil {
		h.enqueueLocked(ac, protocol.TypeLogsUnsub, protocol.BotRef{BotID: botID})
	}
	ls.nodeID = newNode
	if ac := h.agents[newNode]; ac != nil {
		h.enqueueLocked(ac, protocol.TypeLogsSub, protocol.BotRef{BotID: botID})
	}
}

// flushDeletingBackups removes from a machine that just connected the backups whose removal
// waited for it (status deleting), then forgets their records. For a bot that no longer
// exists every backup of it on the machine is removed.
func (h *Hub) flushDeletingBackups(ctx context.Context, nodeID string) {
	list, err := h.st.ListBackupsOnNode(nodeID)
	if err != nil {
		slog.Warn("falha ao listar backups a apagar", "node", nodeID, "error", err.Error())
		return
	}
	byBot := map[string][]string{}
	var order []string
	for _, b := range list {
		if b.Status != store.BackupDeleting {
			continue
		}
		if _, ok := byBot[b.BotID]; !ok {
			order = append(order, b.BotID)
		}
		byBot[b.BotID] = append(byBot[b.BotID], b.ID)
	}
	for _, botID := range order {
		ids := byBot[botID]
		req := protocol.BackupDeleteReq{BotID: botID, BackupIDs: ids}
		if _, err := h.st.GetBot(botID); errors.Is(err, store.ErrNotFound) {
			req = protocol.BackupDeleteReq{BotID: botID, All: true}
		}
		if err := h.Call(ctx, nodeID, protocol.TypeBackupDelete, req, nil); err != nil {
			slog.Warn("falha ao apagar backups pendentes", "node", nodeID, "bot", botID, "error", err.Error())
			continue
		}
		for _, id := range ids {
			if err := h.st.DeleteBackupRecord(id); err != nil && !errors.Is(err, store.ErrNotFound) {
				slog.Warn("falha ao apagar registro de backup", "backup", id, "error", err.Error())
			}
		}
	}
}

// authAgent identifies the node by the request's bearer token, answering 401/500 itself
// when it can't.
func (h *Hub) authAgent(w http.ResponseWriter, r *http.Request) (store.Node, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		writeJSONError(w, http.StatusUnauthorized, "Não autenticado.")
		return store.Node{}, false
	}
	node, err := h.st.NodeByTokenHash(auth.HashToken(tok))
	if errors.Is(err, store.ErrNotFound) {
		slog.Warn("agente com token inválido", "remote", auth.ClientIP(r))
		writeJSONError(w, http.StatusUnauthorized, "Não autenticado.")
		return store.Node{}, false
	}
	if err != nil {
		slog.Error("falha ao consultar máquina", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Erro interno.")
		return store.Node{}, false
	}
	return node, true
}

func readHello(ctx context.Context, conn *websocket.Conn) (protocol.Hello, error) {
	var hello protocol.Hello
	rctx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	_, data, err := conn.Read(rctx)
	if err != nil {
		return hello, err
	}
	var env protocol.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return hello, err
	}
	if env.Type != protocol.TypeHello {
		return hello, fmt.Errorf("primeira mensagem %q", env.Type)
	}
	return hello, env.Decode(&hello)
}

// validStatus reports whether st is a status an agent may report.
func validStatus(st protocol.BotStatus) bool {
	switch st {
	case protocol.StatusRunning, protocol.StatusRestarting, protocol.StatusStopped, protocol.StatusFailed,
		protocol.StatusInstalling, protocol.StatusInstallFailed, protocol.StatusMissing:
		return true
	}
	return false
}

// reconcile stores the hello's node info and sets every DB bot of the node to the status the
// agent reported (missing when absent). Bots of other nodes are never touched.
func (h *Hub) reconcile(nodeID string, hello protocol.Hello) []Event {
	if err := h.st.UpdateNodeInfo(nodeID, hello, time.Now()); err != nil {
		slog.Warn("falha ao salvar dados da máquina", "node", nodeID, "error", err.Error())
	}
	reported := make(map[string]protocol.BotStatus, len(hello.Bots))
	for _, b := range hello.Bots {
		if validStatus(b.Status) {
			reported[b.ID] = b.Status
		}
	}
	bots, err := h.st.ListBots()
	if err != nil {
		slog.Error("falha ao listar bots", "error", err.Error())
		return nil
	}
	var evs []Event
	for _, b := range bots {
		if b.NodeID != nodeID {
			continue
		}
		st, ok := reported[b.ID]
		if !ok {
			st = protocol.StatusMissing
		}
		if st != b.Status {
			if err := h.st.SetBotStatus(b.ID, st); err != nil {
				slog.Warn("falha ao salvar status", "bot", b.ID, "error", err.Error())
				continue
			}
		}
		evs = append(evs, Event{Type: "bot.status", NodeID: nodeID, BotID: b.ID, Status: st})
	}
	return evs
}

// superseded reports whether a connection accepted after ac is already live for its node.
func (h *Hub) superseded(ac *agentConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	cur := h.agents[ac.nodeID]
	return cur != nil && cur.gen > ac.gen
}

// current reports whether ac is its node's live connection. Events from a replaced or
// refused connection are stale and ignored.
func (h *Hub) current(ac *agentConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agents[ac.nodeID] == ac
}

// register makes ac the node's live connection, closing any previous one, and replays the
// subscriptions the browsers currently need. It refuses ac (and closes it) if a connection
// accepted after it is already live.
func (h *Hub) register(ac *agentConn) bool {
	h.mu.Lock()
	old := h.agents[ac.nodeID]
	if old != nil && old.gen > ac.gen {
		h.mu.Unlock()
		ac.cancel()
		return false
	}
	h.agents[ac.nodeID] = ac
	if len(h.browsers) > 0 {
		h.enqueueLocked(ac, protocol.TypeMetricsSub, nil)
	}
	for botID, ls := range h.logSubs {
		if ls.nodeID == ac.nodeID {
			h.enqueueLocked(ac, protocol.TypeLogsSub, protocol.BotRef{BotID: botID})
		}
	}
	h.mu.Unlock()
	if old != nil {
		slog.Info("nova conexão substitui a anterior", "node", ac.nodeID)
		old.cancel()
	}
	return true
}

// agentGone tears down ac. Only the node's current connection marks the node offline.
func (h *Hub) agentGone(ac *agentConn) {
	ac.cancel()
	_ = ac.conn.CloseNow()
	h.mu.Lock()
	current := h.agents[ac.nodeID] == ac
	if current {
		delete(h.agents, ac.nodeID)
		delete(h.metrics, ac.nodeID)
	}
	h.mu.Unlock()
	if current {
		slog.Info("agente desconectado", "node", ac.nodeID)
		// "Visto por último" is when it went offline, not when it connected (M14).
		if err := h.st.SetNodeLastSeen(ac.nodeID, time.Now()); err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("falha ao salvar visto por último", "node", ac.nodeID, "error", err.Error())
		}
		offline := false
		h.Broadcast(Event{Type: "node.status", NodeID: ac.nodeID, Online: &offline})
	}
}

// enqueueLocked queues a fire-and-forget request (its reply is ignored). Called with h.mu held,
// which keeps subscribe/unsubscribe ordered. A full queue means the agent is stuck: the
// connection is dropped, the agent clears its subscriptions and they are replayed on reconnect.
func (h *Hub) enqueueLocked(ac *agentConn, typ string, payload any) {
	env, err := protocol.NewEnvelope("", typ, payload)
	if err != nil {
		return
	}
	select {
	case ac.out <- env:
	default:
		slog.Warn("fila do agente cheia; desconectando", "node", ac.nodeID)
		ac.cancel()
	}
}

func (h *Hub) agentWriter(ac *agentConn) {
	for {
		select {
		case <-ac.ctx.Done():
			return
		case env := <-ac.out:
			b, err := json.Marshal(env)
			if err != nil {
				continue
			}
			wctx, cancel := context.WithTimeout(ac.ctx, writeTimeout)
			err = ac.conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				slog.Warn("falha ao enviar ao agente", "node", ac.nodeID, "error", err.Error())
				ac.cancel()
				return
			}
		}
	}
}

// pinger pings every 30 s; a failed ping closes the connection.
func pinger(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, pcancel := context.WithTimeout(ctx, pingTimeout)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				cancel()
				_ = conn.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) agentReader(ac *agentConn) {
	for {
		_, data, err := ac.conn.Read(ac.ctx)
		if err != nil {
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			slog.Warn("mensagem inválida do agente", "node", ac.nodeID)
			continue
		}
		switch env.Type {
		case protocol.TypeReply:
			h.deliver(ac, env)
		case protocol.TypeBotStatus:
			h.onBotStatus(ac, env)
		case protocol.TypeLog:
			h.onLog(ac, env)
		case protocol.TypeMetrics:
			h.onMetrics(ac, env)
		default:
			slog.Debug("evento desconhecido do agente ignorado", "node", ac.nodeID, "type", env.Type)
		}
	}
}

// deliver hands a reply to its Call, but only if that Call was sent over this connection.
func (h *Hub) deliver(ac *agentConn, env protocol.Envelope) {
	if env.ID == "" {
		return
	}
	h.mu.Lock()
	p := h.pending[env.ID]
	if p != nil && p.ac == ac {
		delete(h.pending, env.ID)
	} else {
		p = nil
	}
	h.mu.Unlock()
	if p != nil {
		p.ch <- env
	}
}

// owns reports whether botID belongs to ac's node (R16), caching answers for 30 s.
func (h *Hub) owns(ac *agentConn, botID string) bool {
	if !protocol.ValidBotID(botID) {
		return false
	}
	now := time.Now()
	gen := h.ownGen.Load() // read before the DB: a RehomeBot after it voids this answer too
	if e, ok := ac.owned[botID]; ok && e.gen == gen && now.Sub(e.at) < ownCacheTTL {
		return e.ok
	}
	b, err := h.st.GetBot(botID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false // transient DB error: don't cache
	}
	ok := err == nil && b.NodeID == ac.nodeID
	if err == nil && !ok {
		slog.Warn("evento para bot de outra máquina ignorado", "node", ac.nodeID, "bot", botID)
	}
	if len(ac.owned) >= ownCacheMax {
		clear(ac.owned)
	}
	ac.owned[botID] = ownEntry{ok: ok, at: now, gen: gen}
	return ok
}

func (h *Hub) onBotStatus(ac *agentConn, env protocol.Envelope) {
	var s protocol.BotState
	if env.Decode(&s) != nil || !validStatus(s.Status) {
		return
	}
	delete(ac.owned, s.ID) // status changes are rare: always check the DB
	if !h.current(ac) || !h.owns(ac, s.ID) {
		return
	}
	if err := h.st.SetBotStatus(s.ID, s.Status); err != nil {
		slog.Warn("falha ao salvar status", "bot", s.ID, "error", err.Error())
		return
	}
	h.Broadcast(Event{Type: "bot.status", NodeID: ac.nodeID, BotID: s.ID, Status: s.Status})
}

func (h *Hub) onLog(ac *agentConn, env protocol.Envelope) {
	var l protocol.LogLine
	if env.Decode(&l) != nil || !h.current(ac) || !h.owns(ac, l.BotID) {
		return
	}
	if len(l.Line) > maxLogLine {
		l.Line = strings.ToValidUTF8(l.Line[:maxLogLine], "")
	}
	data, err := json.Marshal(Event{Type: "log", NodeID: ac.nodeID, BotID: l.BotID, Log: &l})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.Source == "install" {
		r := h.installLogs[l.BotID]
		if r == nil {
			r = &ring{}
			h.installLogs[l.BotID] = r
		}
		r.add(l)
	}
	if ls := h.logSubs[l.BotID]; ls != nil {
		for b := range ls.browsers {
			h.sendLogLocked(b, ac.nodeID, &l, data)
		}
	}
}

func (h *Hub) onMetrics(ac *agentConn, env protocol.Envelope) {
	var m protocol.Metrics
	if env.Decode(&m) != nil {
		return
	}
	bots := m.Bots[:0:0]
	for _, b := range m.Bots {
		if h.owns(ac, b.BotID) {
			bots = append(bots, b)
		}
	}
	m.Bots = bots
	h.mu.Lock()
	current := h.agents[ac.nodeID] == ac
	if current {
		h.metrics[ac.nodeID] = m
	}
	h.mu.Unlock()
	if current {
		h.Broadcast(Event{Type: "metrics", NodeID: ac.nodeID, Metrics: &m})
	}
}

// Call sends a command to the node's agent and waits for the reply, decoding its payload into
// out (if non-nil). Without a ctx deadline it times out after 30 s. A reply error becomes the
// returned error; a lost connection yields ErrNodeOffline.
func (h *Hub) Call(ctx context.Context, nodeID, typ string, payload any, out any) error {
	if !protocol.IsAgentCommand(typ) {
		return fmt.Errorf("comando desconhecido: %q", typ)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	id := strconv.FormatUint(h.seq.Add(1), 36)
	env, err := protocol.NewEnvelope(id, typ, payload)
	if err != nil {
		return err
	}
	p := &pendingCall{ch: make(chan protocol.Envelope, 1)}
	h.mu.Lock()
	ac := h.agents[nodeID]
	if ac == nil {
		h.mu.Unlock()
		return ErrNodeOffline
	}
	p.ac = ac
	h.pending[id] = p
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, id)
		h.mu.Unlock()
	}()

	select {
	case ac.out <- env:
	case <-ac.ctx.Done():
		return ErrNodeOffline
	case <-ctx.Done():
		return ctxErr(ctx)
	}
	select {
	case rep := <-p.ch:
		return decodeReply(rep, out)
	case <-ac.ctx.Done():
		select { // a reply that raced the disconnect still counts
		case rep := <-p.ch:
			return decodeReply(rep, out)
		default:
			return ErrNodeOffline
		}
	case <-ctx.Done():
		return ctxErr(ctx)
	}
}

func ctxErr(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrTimeout
	}
	return ctx.Err()
}

func decodeReply(rep protocol.Envelope, out any) error {
	if rep.Error != "" {
		return errors.New(rep.Error)
	}
	if out != nil && len(rep.Payload) > 0 {
		if err := json.Unmarshal(rep.Payload, out); err != nil {
			return fmt.Errorf("resposta inválida da máquina: %w", err)
		}
	}
	return nil
}

// Disconnect drops the node's live agent connection, if any (used when the node is removed:
// its token is already revoked, so the agent cannot come back).
func (h *Hub) Disconnect(nodeID string) {
	h.mu.Lock()
	ac := h.agents[nodeID]
	h.mu.Unlock()
	if ac != nil {
		ac.cancel()
		_ = ac.conn.CloseNow()
	}
}

// Online reports whether the node has a live agent connection.
func (h *Hub) Online(nodeID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agents[nodeID] != nil
}

// Supports reports whether the node's live agent announced capability c in its hello
// (protocol.Cap*). It is false while the node is offline.
func (h *Hub) Supports(nodeID, c string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ac := h.agents[nodeID]
	return ac != nil && ac.caps[c]
}

// LatestMetrics returns the last metrics sample of a connected node.
func (h *Hub) LatestMetrics(nodeID string) (protocol.Metrics, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m, ok := h.metrics[nodeID]
	return m, ok
}

// InstallLog returns (a copy of) the last 500 install log lines of a bot.
func (h *Hub) InstallLog(botID string) []protocol.LogLine {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r := h.installLogs[botID]; r != nil {
		return r.lines()
	}
	return []protocol.LogLine{}
}

// ClearInstallLog forgets a bot's install log (called before a new deploy).
func (h *Hub) ClearInstallLog(botID string) {
	h.mu.Lock()
	delete(h.installLogs, botID)
	h.mu.Unlock()
}
