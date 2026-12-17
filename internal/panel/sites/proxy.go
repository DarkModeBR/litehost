package sites

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/protocol"
)

const (
	// MaxConnsPerSite caps the requests (WebSockets included, for as long as they stay open)
	// one site serves at a time.
	MaxConnsPerSite = 64
	// SlotWait is how long a request waits for one of its site's slots before the visitor
	// gets the "site sobrecarregado" page.
	SlotWait = 10 * time.Second
	// ResponseHeaderTimeout is how long the bot has to start answering a request.
	ResponseHeaderTimeout = 60 * time.Second

	dialTimeout     = 10 * time.Second
	idleConnTimeout = 60 * time.Second
	maxIdlePerSite  = 8
)

var (
	errNoSite       = errors.New("site não encontrado")
	errOffline      = errors.New("a máquina do bot está offline")
	errBusy         = errors.New("o site atingiu o limite de conexões")
	errRouteChanged = errors.New("o site mudou de lugar")
)

// Options tunes the proxy; zero fields take the defaults above (tests use small values).
type Options struct {
	MaxConns              int
	SlotWait              time.Duration
	ResponseHeaderTimeout time.Duration
}

func (o Options) withDefaults() Options {
	if o.MaxConns <= 0 {
		o.MaxConns = MaxConnsPerSite
	}
	if o.SlotWait <= 0 {
		o.SlotWait = SlotWait
	}
	if o.ResponseHeaderTimeout <= 0 {
		o.ResponseHeaderTimeout = ResponseHeaderTimeout
	}
	return o
}

type siteKey struct{}

// Handler routes requests whose Host is <slug>.<domain> (any :port ignored) to that bot's
// site, and every other request to next, untouched. It must wrap the whole panel, so a
// site's requests never meet the panel's handlers, sessions or headers (CSP).
//
// The proxy is an httputil.ReverseProxy whose Transport dials each connection as a tcp
// tunnel (hub.OpenTunnel) to the bot's machine, used as a net.Conn (websocket.NetConn); the
// agent connects it to 127.0.0.1:<port>. WebSocket upgrades pass through. An unknown or
// disabled slug gets a 404 page; a machine offline, a bot that does not answer or any other
// proxy failure gets a 502 page, a bot too slow to answer a 504 page and a site with all
// its slots taken, after SlotWait, a 503 page.
//
// Every wait is bounded: a slot (SlotWait), the tunnel (dialTimeout), the bot's response
// headers (ResponseHeaderTimeout). The visitor's side is bounded by the panel's http.Server
// (ReadHeaderTimeout, IdleTimeout); there is no overall deadline, so long downloads and
// WebSockets keep working.
func Handler(domain string, reg *Registry, h *hub.Hub, next http.Handler) http.Handler {
	return HandlerWith(domain, reg, h, next, Options{})
}

// HandlerWith is Handler with opts.
func HandlerWith(domain string, reg *Registry, h *hub.Hub, next http.Handler, opts Options) http.Handler {
	opts = opts.withDefaults()
	p := &proxy{reg: reg, hub: h, opts: opts, slots: map[string]chan struct{}{}, conns: map[string]chan struct{}{}}
	p.tr = &http.Transport{
		Proxy:       nil, // never an environment proxy: the "host" is a route key
		DialContext: p.dial,
		// No MaxConnsPerHost: its queue has no deadline. The site's slots (in the handler) cap
		// the requests, and dial caps the tunnels.
		MaxIdleConnsPerHost:   maxIdlePerSite,
		IdleConnTimeout:       idleConnTimeout,
		ResponseHeaderTimeout: opts.ResponseHeaderTimeout,
		DisableCompression:    true, // pass the bot's encoding through as it is
		ForceAttemptHTTP2:     false,
		ExpectContinueTimeout: time.Second,
	}
	p.rp = &httputil.ReverseProxy{
		Rewrite:      p.rewrite,
		Transport:    p.tr,
		ErrorHandler: p.fail,
		ErrorLog:     nil,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug, ok := SlugOf(r.Host, domain)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		botID, node, port, found := reg.Lookup(slug)
		if !found || CheckSlug(slug) != "" {
			writePage(w, http.StatusNotFound, pageNotFound)
			return
		}
		if !h.Online(node) {
			writePage(w, http.StatusBadGateway, pageBadGateway)
			return
		}
		if g := reg.Gen(); g != p.lastGen() { // a site moved or changed: no conn to its old place
			p.newGen(g)
			p.tr.CloseIdleConnections()
		}
		release, ok := p.acquire(r.Context(), slug)
		if !ok {
			if r.Context().Err() == nil {
				w.Header().Set("Retry-After", "5")
				writePage(w, http.StatusServiceUnavailable, pageBusy)
			}
			return
		}
		defer release()
		key := routeKey(slug, botID, node, port)
		p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), siteKey{}, key)))
	})
}

type proxy struct {
	reg  *Registry
	hub  *hub.Hub
	opts Options
	tr   *http.Transport
	rp   *httputil.ReverseProxy

	mu    sync.Mutex
	gen   uint64
	slots map[string]chan struct{} // slug → the site's request slots (opts.MaxConns)
	conns map[string]chan struct{} // route key → its tunnels (opts.MaxConns + maxIdlePerSite)
}

func (p *proxy) lastGen() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen
}

// newGen records the registry's generation and forgets unused slot sets (sites gone).
func (p *proxy) newGen(g uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen = g
	for _, m := range []map[string]chan struct{}{p.slots, p.conns} {
		for k, c := range m {
			if len(c) == 0 {
				delete(m, k)
			}
		}
	}
}

func (p *proxy) sem(m map[string]chan struct{}, key string, n int) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := m[key]
	if s == nil {
		s = make(chan struct{}, n)
		m[key] = s
	}
	return s
}

// acquire takes one of the site's request slots, waiting at most opts.SlotWait. It is held
// for the whole request, an upgraded WebSocket's life included.
func (p *proxy) acquire(ctx context.Context, slug string) (release func(), ok bool) {
	s := p.sem(p.slots, slug, p.opts.MaxConns)
	select {
	case s <- struct{}{}:
		return func() { <-s }, true
	default:
	}
	t := time.NewTimer(p.opts.SlotWait)
	defer t.Stop()
	select {
	case s <- struct{}{}:
		return func() { <-s }, true
	case <-t.C:
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}

// routeKey is the Transport's pool key for a site at one place: the slug plus a digest of
// where it lives. A connection to a site's old place (bot, machine or port changed while it
// was busy) goes back to an old key's pool, which no new request uses, so it is never reused.
func routeKey(slug, botID, node string, port int) string {
	h := fnv.New64a()
	_, _ = io.WriteString(h, botID+"\x00"+node+"\x00"+strconv.Itoa(port))
	return slug + "." + strconv.FormatUint(h.Sum64(), 36)
}

// rewrite builds the request the bot gets: the URL's host is the route key (the Transport's
// pool and dial key), the Host header is the one the visitor used, X-Forwarded-* come from
// this request only (whatever the client sent is dropped), and the panel's session cookie,
// under both its names, is removed (it is host-only, so a browser never sends it here; this
// is defense in depth).
func (p *proxy) rewrite(pr *httputil.ProxyRequest) {
	key, _ := pr.In.Context().Value(siteKey{}).(string)
	pr.Out.URL.Scheme = "http"
	pr.Out.URL.Host = key
	pr.Out.Host = pr.In.Host
	pr.SetXForwarded()
	stripCookie(pr.Out.Header, auth.SessionCookie, auth.DevSessionCookie)
}

// stripCookie removes the cookies named names from every Cookie header of h.
func stripCookie(h http.Header, names ...string) {
	vals := h.Values("Cookie")
	if len(vals) == 0 {
		return
	}
	var kept []string
	for _, v := range vals {
		for part := range strings.SplitSeq(v, ";") {
			part = strings.TrimSpace(part)
			n, _, _ := strings.Cut(part, "=")
			if part == "" || slices.Contains(names, strings.TrimSpace(n)) {
				continue
			}
			kept = append(kept, part)
		}
	}
	h.Del("Cookie")
	if len(kept) > 0 {
		h.Set("Cookie", strings.Join(kept, "; "))
	}
}

// dial opens one connection to a site: a tcp tunnel to where its route key says it lives,
// if that is still where the registry says it lives, within the route's tunnel cap.
func (p *proxy) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	key, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	slug, _, _ := strings.Cut(key, ".")
	botID, node, port, ok := p.reg.Lookup(slug)
	if !ok {
		return nil, errNoSite
	}
	if routeKey(slug, botID, node, port) != key {
		return nil, errRouteChanged
	}
	if !p.hub.Online(node) {
		return nil, errOffline
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	sem := p.sem(p.conns, key, p.opts.MaxConns+maxIdlePerSite)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, errBusy
	}
	args, _ := json.Marshal(protocol.TCPArgs{Port: port})
	ws, err := p.hub.OpenTunnel(ctx, node, protocol.TunnelOpenReq{Kind: protocol.TunnelTCP, BotID: botID, Args: args})
	if err != nil {
		<-sem
		return nil, err
	}
	// The conn lives until the Transport (or the upgraded connection's copy) closes it: not
	// bound to the dial's context.
	nc := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	return &siteConn{Conn: nc, release: func() { <-sem }}, nil
}

// siteConn gives its connection slot back once, when closed.
type siteConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *siteConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

func (p *proxy) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNoSite) {
		writePage(w, http.StatusNotFound, pageNotFound)
		return
	}
	if r.Context().Err() != nil {
		return // the visitor left
	}
	slog.Debug("site do bot não respondeu", "host", r.Host, "error", err.Error())
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		writePage(w, http.StatusGatewayTimeout, pageGatewayTimeout)
		return
	}
	writePage(w, http.StatusBadGateway, pageBadGateway)
}

func writePage(w http.ResponseWriter, code int, page string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(page))
}
