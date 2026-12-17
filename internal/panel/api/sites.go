package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"litehost/internal/panel/sites"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

const msgSitePort = "A porta deve ficar entre 1024 e 65535."

// siteView is a bot's site in the bot's view. The address is Prefix + slug + Suffix (the UI
// previews it while the slug is typed); URL is that address, "" while there is no slug.
type siteView struct {
	Enabled bool   `json:"enabled"`
	Slug    string `json:"slug"`
	Port    int    `json:"port"`
	URL     string `json:"url"`
	Prefix  string `json:"prefix"`
	Suffix  string `json:"suffix"`
}

// siteAffixes is what goes around a slug in a site's address: the panel origin's scheme,
// then "." + the site domain (Config.SiteDomain, else the origin's host) and the origin's
// port, if any.
func siteAffixes(cfg Config) (prefix, suffix string) {
	scheme, host, port := "https", "", ""
	if u, err := url.Parse(cfg.Origin); err == nil {
		if u.Scheme != "" {
			scheme = u.Scheme
		}
		host, port = u.Hostname(), u.Port()
	}
	domain := cfg.SiteDomain
	if domain == "" {
		domain = host
	}
	suffix = "." + domain
	if port != "" {
		suffix += ":" + port
	}
	return scheme + "://", suffix
}

func (s *server) viewSite(site store.Site) siteView {
	prefix, suffix := siteAffixes(s.cfg)
	v := siteView{Enabled: site.Enabled, Slug: site.Slug, Port: site.Port, Prefix: prefix, Suffix: suffix}
	if site.Slug != "" {
		v.URL = prefix + site.Slug + suffix
	}
	return v
}

// sitePort is the PORT a site gives the bot (0 = none).
func sitePort(site store.Site) int {
	if site.Enabled {
		return site.Port
	}
	return 0
}

// putSite saves the bot's site {enabled, slug, port}. When that changes the PORT the bot gets,
// the new env goes to its machine without a restart (set-env noRestart) and the answer says
// whether a restart is needed for the bot to see it: {site, restartNeeded}.
func (s *server) putSite(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled bool   `json:"enabled"`
		Slug    string `json:"slug"`
		Port    int    `json:"port"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	site := store.Site{Enabled: body.Enabled, Slug: strings.ToLower(strings.TrimSpace(body.Slug)), Port: body.Port}
	if site.Enabled || site.Slug != "" {
		if msg := sites.CheckSlug(site.Slug); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	if (site.Enabled || site.Port != 0) && !protocol.ValidSitePort(site.Port) {
		writeError(w, http.StatusBadRequest, msgSitePort)
		return
	}
	b, unlock, ok := s.quickLock(w, r, b) // not while a restore or move changes the bot's machine
	if !ok {
		return
	}
	defer unlock()
	old := b.Site
	envChanged := sitePort(old) != sitePort(site)
	if envChanged && !s.hub.Online(b.NodeID) {
		writeError(w, http.StatusServiceUnavailable, msgOffline)
		return
	}
	if err := s.st.SetBotSite(b.ID, site); err != nil {
		switch {
		case errors.Is(err, store.ErrSlugTaken):
			writeError(w, http.StatusConflict, "Esse endereço já é usado por outro bot.")
		case errors.Is(err, store.ErrPortTaken):
			writeError(w, http.StatusConflict, fmt.Sprintf("Outro bot desta máquina já usa a porta %d.", site.Port))
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, msgBotNotFound)
		default:
			internalError(w, r, err)
		}
		return
	}
	if envChanged {
		nb := b
		nb.Site = site
		undo := func() { // the bot's machine did not take the new PORT: keep the site as it was
			if err := s.st.SetBotSite(b.ID, old); err != nil {
				slog.Error("falha ao desfazer o site do bot", "bot", b.ID, "error", err.Error())
			}
		}
		env, err := s.st.AgentEnv(nb)
		if err != nil {
			undo()
			internalError(w, r, err)
			return
		}
		if err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypeSetEnv,
			protocol.SetEnvReq{BotID: b.ID, Env: env, NoRestart: true}, nil); err != nil {
			undo()
			callError(w, r, err)
			return
		}
	}
	live := b.Status == protocol.StatusRunning || b.Status == protocol.StatusRestarting
	writeJSON(w, http.StatusOK, map[string]any{"site": s.viewSite(site), "restartNeeded": envChanged && live})
}
