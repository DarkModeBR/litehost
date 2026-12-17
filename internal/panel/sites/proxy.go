package sites

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/protocol"
)

const (
	// MaxConnsPerSite caps the connections (HTTP and upgraded WebSockets) open to one site.
	MaxConnsPerSite = 64
	dialTimeout     = 10 * time.Second
	idleConnTimeout = 60 * time.Second
)

var (
	errNoSite  = errors.New("site não encontrado")
	errOffline = errors.New("a máquina do bot está offline")
	errBusy    = errors.New("o site atingiu o limite de conexões")
)

type siteKey struct{}

// Handler routes requests whose Host is <slug>.<domain> (any :port ignored) to that bot's
// site, and every other request to next, untouched. It must wrap the whole panel, so a
// site's requests never meet the panel's handlers, sessions or headers (CSP).
//
// The proxy is an httputil.ReverseProxy whose Transport dials each connection as a tcp
// tunnel (hub.OpenTunnel) to the bot's machine, used as a net.Conn (websocket.NetConn); the
// agent connects it to 127.0.0.1:<port>. WebSocket upgrades pass through. An unknown or
// disabled slug gets a 404 page; a machine offline, a bot that does not answer or any other
// proxy failure gets a 502 page.
func Handler(domain string, reg *Registry, h *hub.Hub, next http.Handler) http.Handler {
	p := &proxy{reg: reg, hub: h, slots: map[string]chan struct{}{}}
	p.tr = &http.Transport{
		Proxy:                 nil, // never an environment proxy: the "host" is a slug
		DialContext:           p.dial,
		MaxConnsPerHost:       MaxConnsPerSite,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       idleConnTimeout,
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
		_, node, _, found := reg.Lookup(slug)
		if !found || CheckSlug(slug) != "" {
			writePage(w, http.StatusNotFound, pageNotFound)
			return
		}
		if !h.Online(node) {
			writePage(w, http.StatusBadGateway, pageBadGateway)
			return
		}
		if g := reg.Gen(); g != p.lastGen() { // a site moved or changed: no conn to its old place
			p.setGen(g)
			p.tr.CloseIdleConnections()
		}
		p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), siteKey{}, slug)))
	})
}

type proxy struct {
	reg *Registry
	hub *hub.Hub
	tr  *http.Transport
	rp  *httputil.ReverseProxy

	mu    sync.Mutex
	gen   uint64
	slots map[string]chan struct{} // slug → MaxConnsPerSite tokens
}

func (p *proxy) lastGen() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen
}

func (p *proxy) setGen(g uint64) {
	p.mu.Lock()
	p.gen = g
	p.mu.Unlock()
}

func (p *proxy) sem(slug string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.slots[slug]
	if s == nil {
		s = make(chan struct{}, MaxConnsPerSite)
		p.slots[slug] = s
	}
	return s
}

// rewrite builds the request the bot gets: the URL's host is the slug (the Transport's pool
// and dial key), the Host header is the one the visitor used, X-Forwarded-* come from this
// request only (whatever the client sent is dropped), and the panel's session cookie is
// removed (it is host-only, so a browser never sends it here; this is defense in depth).
func (p *proxy) rewrite(pr *httputil.ProxyRequest) {
	slug, _ := pr.In.Context().Value(siteKey{}).(string)
	pr.Out.URL.Scheme = "http"
	pr.Out.URL.Host = slug
	pr.Out.Host = pr.In.Host
	pr.SetXForwarded()
	stripCookie(pr.Out.Header, auth.SessionCookie)
}

// stripCookie removes the cookie name from every Cookie header of h.
func stripCookie(h http.Header, name string) {
	vals := h.Values("Cookie")
	if len(vals) == 0 {
		return
	}
	var kept []string
	for _, v := range vals {
		for part := range strings.SplitSeq(v, ";") {
			part = strings.TrimSpace(part)
			n, _, _ := strings.Cut(part, "=")
			if part == "" || strings.TrimSpace(n) == name {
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

// dial opens one connection to a site: a tcp tunnel to the bot's machine (as the registry
// says now, so a moved bot is reached where it lives), within the site's connection cap.
func (p *proxy) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	slug, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	botID, node, port, ok := p.reg.Lookup(slug)
	if !ok {
		return nil, errNoSite
	}
	if !p.hub.Online(node) {
		return nil, errOffline
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	sem := p.sem(slug)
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
	if r.Context().Err() == nil {
		slog.Debug("site do bot não respondeu", "host", r.Host, "error", err.Error())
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
