// Package sites publishes a bot's own web server at <slug>.<panel domain>: the registry of
// enabled sites (an in-memory copy of the store, kept current by store.OnBotsChanged), the
// autocert host policy built on it, and the reverse proxy that reaches the bot through a tcp
// tunnel to its machine.
package sites

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/acme/autocert"

	"litehost/internal/panel/store"
)

// Messages of CheckSlug.
const (
	MsgSlugEmpty    = "Escolha o endereço do site."
	MsgSlugFormat   = "Use de 1 a 32 letras minúsculas, números ou hífens, sem hífen no começo nem no fim."
	MsgSlugReserved = "Esse endereço é reservado; escolha outro."
)

var slugRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// Reserved are slugs no bot may take.
var Reserved = []string{"www", "api", "painel", "admin", "mail"}

// CheckSlug returns "" when slug can name a site, else the pt-BR reason.
func CheckSlug(slug string) string {
	switch {
	case slug == "":
		return MsgSlugEmpty
	case !slugRE.MatchString(slug):
		return MsgSlugFormat
	case slices.Contains(Reserved, slug):
		return MsgSlugReserved
	}
	return ""
}

// SlugOf returns the site part of host when host (any :port and final dot dropped, case
// ignored) is a subdomain of domain; ok is false for any other host, the domain itself
// included. The slug is not checked: "a.b" comes back for a.b.<domain>.
func SlugOf(host, domain string) (slug string, ok bool) {
	if domain == "" {
		return "", false
	}
	host = strings.TrimSuffix(strings.ToLower(stripPort(host)), ".") // "x.domain." is "x.domain"
	sub, found := strings.CutSuffix(host, "."+strings.ToLower(domain))
	if !found || sub == "" {
		return "", false
	}
	return sub, true
}

func stripPort(host string) string {
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		return host[:i]
	}
	return host
}

type entry struct {
	botID, nodeID string
	port          int
}

// Registry is the set of enabled sites, by slug, held in memory: the TLS host policy and the
// proxy never read the database. Every store write that can change a site (saved, bot
// moved, bot deleted) reloads it before the write returns.
type Registry struct {
	st *store.Store

	mu     sync.RWMutex
	bySlug map[string]entry
	stale  bool          // the last reload failed: the next Lookup retries it
	gen    atomic.Uint64 // bumped on every reload (the proxy then drops idle conns)
}

// NewRegistry loads the enabled sites and subscribes to the store's changes.
func NewRegistry(st *store.Store) (*Registry, error) {
	r := &Registry{st: st}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	st.OnBotsChanged(func() {
		if err := r.Reload(); err != nil {
			slog.Error("falha ao recarregar os sites dos bots", "error", err.Error())
		}
	})
	return r, nil
}

// Reload reads the enabled sites from the store again.
func (r *Registry) Reload() error {
	list, err := r.st.ListSites()
	if err != nil {
		r.mu.Lock()
		r.stale = true
		r.mu.Unlock()
		return err
	}
	m := make(map[string]entry, len(list))
	for _, s := range list {
		m[s.Slug] = entry{botID: s.BotID, nodeID: s.NodeID, port: s.Port}
	}
	r.mu.Lock()
	r.bySlug, r.stale = m, false
	r.mu.Unlock()
	r.gen.Add(1)
	return nil
}

// Gen changes whenever the registry is reloaded.
func (r *Registry) Gen() uint64 { return r.gen.Load() }

// Lookup returns the bot, machine and port of the enabled site slug.
func (r *Registry) Lookup(slug string) (botID, nodeID string, port int, ok bool) {
	r.mu.RLock()
	stale := r.stale
	r.mu.RUnlock()
	if stale { // only after a failed reload: one retry, not a read per request
		if err := r.Reload(); err != nil {
			slog.Warn("falha ao recarregar os sites dos bots", "error", err.Error())
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.bySlug[slug]
	return e.botID, e.nodeID, e.port, ok
}

var errHostNotAllowed = errors.New("host não permitido")

// HostPolicy allows a certificate for domain itself and for <slug>.<domain> of every enabled
// site, and nothing else: Let's Encrypt's rate limits must never be spent on a name a
// stranger points at the panel.
func (r *Registry) HostPolicy(domain string) autocert.HostPolicy {
	domain = strings.ToLower(domain)
	return func(_ context.Context, host string) error {
		host = strings.ToLower(host)
		if host == domain && domain != "" {
			return nil
		}
		if slug, ok := SlugOf(host, domain); ok && CheckSlug(slug) == "" {
			if _, _, _, ok := r.Lookup(slug); ok {
				return nil
			}
		}
		return errHostNotAllowed
	}
}
