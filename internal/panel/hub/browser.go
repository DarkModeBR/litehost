package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
)

const (
	browserReadLimit = 64 << 10
	browserQueue     = 256
	logHeadroom      = 32 // queue slots log lines never take, so status/metrics events still fit
)

type browserConn struct {
	conn    *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	out     chan []byte         // pre-marshalled events; drained by the writer goroutine
	subs    map[string]struct{} // bot IDs whose log this browser follows; guarded by Hub.mu
	dropped map[string]int      // log lines skipped per bot while the queue was full; guarded by Hub.mu
}

type logSub struct {
	nodeID   string
	browsers map[*browserConn]struct{}
}

// ServeBrowser serves the browser event stream. The caller has already checked the session;
// the Origin header must equal the panel origin exactly (403 otherwise, no upgrade).
// Browsers may send {"type":"logs.subscribe"|"logs.unsubscribe","botId":"…"}; anything else is ignored.
func (h *Hub) ServeBrowser(w http.ResponseWriter, r *http.Request) {
	if h.origin == "" || r.Header.Get("Origin") != h.origin {
		writeJSONError(w, http.StatusForbidden, "Origem não permitida.")
		return
	}
	// The Origin was verified above (exact match), stricter than the library's host check.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(browserReadLimit)
	ctx, cancel := context.WithCancel(context.Background())
	b := &browserConn{conn: conn, ctx: ctx, cancel: cancel,
		out: make(chan []byte, browserQueue), subs: map[string]struct{}{}, dropped: map[string]int{}}
	h.addBrowser(b)
	defer h.removeBrowser(b)
	go b.writer()
	go pinger(ctx, cancel, conn)

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg struct {
			Type  string `json:"type"`
			BotID string `json:"botId"`
		}
		if json.Unmarshal(data, &msg) != nil || !protocol.ValidBotID(msg.BotID) {
			continue
		}
		switch msg.Type {
		case protocol.TypeLogsSub:
			h.subscribeLogs(b, msg.BotID)
		case protocol.TypeLogsUnsub:
			h.mu.Lock()
			h.dropSubLocked(b, msg.BotID)
			h.mu.Unlock()
		}
	}
}

func (b *browserConn) writer() {
	for {
		select {
		case <-b.ctx.Done():
			return
		case data := <-b.out:
			wctx, cancel := context.WithTimeout(b.ctx, writeTimeout)
			err := b.conn.Write(wctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				b.cancel()
				return
			}
		}
	}
}

// addBrowser registers b; the first browser turns metrics on in every agent.
func (h *Hub) addBrowser(b *browserConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.browsers[b] = struct{}{}
	if len(h.browsers) == 1 {
		for _, ac := range h.agents {
			h.enqueueLocked(ac, protocol.TypeMetricsSub, nil)
		}
	}
}

// removeBrowser releases b's log subscriptions; the last browser turns metrics off.
func (h *Hub) removeBrowser(b *browserConn) {
	b.cancel()
	_ = b.conn.CloseNow()
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.browsers[b]; !ok {
		return
	}
	delete(h.browsers, b)
	for botID := range b.subs {
		h.dropSubLocked(b, botID)
	}
	if len(h.browsers) == 0 {
		for _, ac := range h.agents {
			h.enqueueLocked(ac, protocol.TypeMetricsUnsub, nil)
		}
	}
}

// subscribeLogs adds b to botID's log followers; the first follower subscribes the agent.
func (h *Hub) subscribeLogs(b *browserConn, botID string) {
	for range 3 {
		gen := h.ownGen.Load()
		bot, err := h.st.GetBot(botID) // outside the lock
		if err != nil {
			return
		}
		if h.subscribeLogsAt(b, botID, bot.NodeID, gen) {
			return
		}
	}
}

// subscribeLogsAt is subscribeLogs with the bot's machine read at ownGen gen; it reports false
// (doing nothing) when a RehomeBot ran since, so the machine must be read again.
func (h *Hub) subscribeLogsAt(b *browserConn, botID, nodeID string, gen uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.logSubs[botID] == nil && h.ownGen.Load() != gen {
		return false
	}
	if _, live := h.browsers[b]; !live {
		return true
	}
	if _, dup := b.subs[botID]; dup {
		return true
	}
	b.subs[botID] = struct{}{}
	ls := h.logSubs[botID]
	if ls == nil {
		ls = &logSub{nodeID: nodeID, browsers: map[*browserConn]struct{}{}}
		h.logSubs[botID] = ls
	}
	ls.browsers[b] = struct{}{}
	if len(ls.browsers) == 1 {
		if ac := h.agents[ls.nodeID]; ac != nil {
			h.enqueueLocked(ac, protocol.TypeLogsSub, protocol.BotRef{BotID: botID})
		}
	}
	return true
}

// dropSubLocked removes b from botID's followers; the last one unsubscribes the agent.
func (h *Hub) dropSubLocked(b *browserConn, botID string) {
	if _, ok := b.subs[botID]; !ok {
		return
	}
	delete(b.subs, botID)
	ls := h.logSubs[botID]
	if ls == nil {
		return
	}
	delete(ls.browsers, b)
	if len(ls.browsers) == 0 {
		delete(h.logSubs, botID)
		if ac := h.agents[ls.nodeID]; ac != nil {
			h.enqueueLocked(ac, protocol.TypeLogsUnsub, protocol.BotRef{BotID: botID})
		}
	}
}

// sendBrowserLocked queues data for b without blocking; a browser that can't keep up is closed.
func (h *Hub) sendBrowserLocked(b *browserConn, data []byte) {
	select {
	case b.out <- data:
	default:
		if b.ctx.Err() == nil {
			slog.Warn("navegador lento; desconectando")
			b.cancel()
		}
	}
}

// sendLogLocked queues a log event for b. Log lines are droppable (M9): while b's queue is
// nearly full a line is skipped and counted instead of disconnecting the browser, and a
// marker line reports the gap once there is room again. Called with h.mu held; every sender
// holds h.mu, so the room seen by len(b.out) can only grow until the send.
func (h *Hub) sendLogLocked(b *browserConn, nodeID string, l *protocol.LogLine, data []byte) {
	full := func() bool { return len(b.out) >= browserQueue-logHeadroom }
	if n := b.dropped[l.BotID]; n > 0 {
		if full() {
			b.dropped[l.BotID] = n + 1
			return
		}
		marker, err := json.Marshal(Event{Type: "log", NodeID: nodeID, BotID: l.BotID, Log: &protocol.LogLine{
			BotID: l.BotID, Source: l.Source, Time: l.Time,
			Line: fmt.Sprintf("… %d linha(s) omitida(s): a conexão com o navegador estava lenta …", n),
		}})
		if err == nil {
			b.out <- marker
		}
		delete(b.dropped, l.BotID)
	}
	if full() {
		b.dropped[l.BotID]++
		return
	}
	b.out <- data
}

// Broadcast sends ev to every connected browser. It never blocks on a slow browser.
func (h *Hub) Broadcast(ev Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for b := range h.browsers {
		h.sendBrowserLocked(b, data)
	}
}
