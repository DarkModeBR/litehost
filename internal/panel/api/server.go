// Package api is the panel's HTTP JSON API, used by the browser SPA and by the agents.
//
// Every response is JSON ({"error":"<pt-BR>"} on failure) with Cache-Control: no-store.
// Every id taken from a path or body is validated before it reaches the store, hub or disk.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/backups"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/panelbackup"
	"litehost/internal/panel/store"
	"litehost/internal/panel/uploads"
	"litehost/internal/protocol"
)

// Config configures the API.
type Config struct {
	Origin         string // exact panel origin, e.g. https://x.duckdns.org
	Dev            bool   // cookies without Secure (plain-HTTP development)
	MaxUploadBytes int64  // default 100 MB
	Version        string
	LoginDelayUnit time.Duration // progressive delay per recent failure (default 1 s)
	Jobs           *jobs.Jobs    // per-bot job lock; nil → a fresh one
	// Backups makes and serves bot backups; nil → one built on the API's store, hub and Jobs.
	Backups *backups.Service
	// SiteDomain: bot sites live at <slug>.<SiteDomain> (with Origin's scheme and port);
	// "" → Origin's host name.
	SiteDomain string
	// PanelBackup makes and serves the panel's own backup; its nil Jobs and Backups are filled
	// with the API's. nil → the /api/panel-backup routes answer 503.
	PanelBackup *panelbackup.Service
}

const (
	maxJSONBody      = 1 << 20
	multipartSlack   = 1 << 20
	defaultMaxUpload = 100 << 20
	msgInternal      = "Erro interno."
	msgBadRequest    = "Requisição inválida."
	msgOffline       = "A máquina está offline; tente novamente quando ela voltar."
	msgBotNotFound   = "Bot não encontrado."
	msgJobBusy       = "Já existe uma operação em andamento neste bot."
)

type server struct {
	cfg Config
	st  *store.Store
	hub *hub.Hub
	up  *uploads.Uploads
	lim *auth.Limiter
	job *jobs.Jobs
	bk  *backups.Service
	pb  *panelbackup.Service

	verifySem chan struct{} // caps concurrent argon2 verifications (R14)
	createMu  sync.Mutex    // serialises node choice + bot creation
}

// NewServer returns the handler for every /api route.
func NewServer(cfg Config, st *store.Store, h *hub.Hub, up *uploads.Uploads, lim *auth.Limiter) http.Handler {
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = defaultMaxUpload
	}
	if cfg.Jobs == nil {
		cfg.Jobs = jobs.New()
	}
	if cfg.Backups == nil {
		cfg.Backups = &backups.Service{St: st, Hub: h, Jobs: cfg.Jobs}
	}
	if pb := cfg.PanelBackup; pb != nil {
		if pb.Jobs == nil {
			pb.Jobs = cfg.Jobs
		}
		if pb.Backups == nil {
			pb.Backups = cfg.Backups
		}
	}
	h.SetJobs(cfg.Jobs) // the tombstone cleanup must see the same job lock as the API
	s := &server{cfg: cfg, st: st, hub: h, up: up, lim: lim, job: cfg.Jobs, bk: cfg.Backups, pb: cfg.PanelBackup, verifySem: make(chan struct{}, 2)}
	mux := http.NewServeMux()
	open := func(pattern string, fn http.HandlerFunc) { mux.Handle(pattern, fn) }
	priv := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, sameOrigin(auth.RequireSession(st, auth.CookieName(cfg.Dev), fn)))
	}

	open("POST /api/login", s.login)
	priv("POST /api/logout", s.logout)
	priv("GET /api/me", s.me)
	priv("POST /api/password", s.changePassword)

	priv("GET /api/nodes", s.listNodes)
	priv("POST /api/nodes", s.createNode)
	priv("PATCH /api/nodes/{id}", s.updateNode)
	priv("DELETE /api/nodes/{id}", s.deleteNode)

	priv("POST /api/uploads", s.upload)

	priv("GET /api/bots", s.listBots)
	priv("POST /api/bots", s.createBot)
	priv("GET /api/bots/{id}", s.getBot)
	priv("PATCH /api/bots/{id}", s.patchBot)
	priv("DELETE /api/bots/{id}", s.deleteBot)
	for _, a := range []struct{ name, typ string }{
		{"start", protocol.TypeStart}, {"stop", protocol.TypeStop}, {"restart", protocol.TypeRestart},
	} {
		priv("POST /api/bots/{id}/"+a.name, s.botAction(a.typ))
	}
	priv("POST /api/bots/{id}/restore", s.restoreBot) // a backup ({backupId,nodeId}) or, empty, the previous code
	priv("POST /api/bots/{id}/move", s.moveBot)
	priv("GET /api/bots/{id}/env", s.getEnv)
	priv("PUT /api/bots/{id}/env", s.putEnv)
	priv("PUT /api/bots/{id}/site", s.putSite)
	priv("POST /api/bots/{id}/update/preview", s.previewUpdate)
	priv("POST /api/bots/{id}/update", s.updateBot)
	priv("GET /api/bots/{id}/install-log", s.installLog)
	priv("GET /api/bots/{id}/versions", s.listVersions)
	priv("POST /api/bots/{id}/versions/{vid}/preview", s.previewVersion)
	priv("POST /api/bots/{id}/versions/{vid}/apply", s.applyVersion)
	priv("GET /api/bots/{id}/backups", s.listBackups)
	priv("POST /api/bots/{id}/backups", s.startBackup)
	priv("GET /api/bots/{id}/backups/{bid}/download", s.downloadBackup)
	priv("DELETE /api/bots/{id}/backups/{bid}", s.deleteBackup)
	priv("GET /api/bots/{id}/files", s.listFiles)
	priv("DELETE /api/bots/{id}/files", s.deleteFile)
	priv("GET /api/bots/{id}/files/content", s.readFile)
	priv("PUT /api/bots/{id}/files/content", s.writeFile)
	priv("POST /api/bots/{id}/files/mkdir", s.mkdirFile)
	priv("POST /api/bots/{id}/files/rename", s.renameFile)
	priv("GET /api/bots/{id}/files/download", s.downloadFile)
	priv("POST /api/bots/{id}/files/upload", s.uploadFile)

	priv("GET /api/panel-backup", s.panelBackupStatus)
	priv("POST /api/panel-backup", s.startPanelBackup)
	priv("GET /api/panel-backup/download", s.downloadPanelBackup)

	priv("GET /api/ws", h.ServeBrowser) // the hub checks Origin itself (R15)
	open("GET /api/agent/ws", h.ServeAgent)
	open("GET /api/agent/download/{botId}", s.agentDownload)
	open("GET /api/agent/tunnel/{id}", h.ServeTunnel)

	open("GET /install/agent.sh", s.installScript)
	open("GET /install/litehost-agent", s.installBinary)

	open("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "Rota não encontrada.")
	})
	return auth.CheckOrigin(cfg.Origin, mux)
}

// ---- response helpers ----

func setJSONHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}

// downloadCSP goes on every file the panel serves for download: should a browser ever render
// one (a bot-planted .html or .svg), it runs in a sandbox with nothing allowed.
const downloadCSP = "sandbox; default-src 'none'"

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("falha ao serializar resposta", "error", err.Error())
		code, b = http.StatusInternalServerError, []byte(`{"error":"`+msgInternal+`"}`)
	}
	setJSONHeaders(w)
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

// sameOrigin refuses requests a browser says come from another site (Sec-Fetch-Site
// "same-site" or "cross-site"), GETs included: a sibling subdomain must not read or drive the
// panel with its cookie. same-origin, none (typed or bookmarked) and no header (old browsers,
// scripts) pass; the Origin check still applies to those.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Sec-Fetch-Site") {
		case "same-site", "cross-site":
			writeError(w, http.StatusForbidden, "Requisição de outro site recusada.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeOK(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

// internalError logs err and answers 500 without exposing its text.
func internalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("erro interno na API", "method", r.Method, "path", r.URL.Path, "error", err.Error())
	writeError(w, http.StatusInternalServerError, msgInternal)
}

// decodeJSON reads a ≤1 MB JSON body into v; on failure it answers 400 and returns false.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeBody(w, r, v, false)
}

// decodeOptionalJSON is decodeJSON for a body that may be empty (v is then left as it is).
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeBody(w, r, v, true)
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any, optional bool) bool {
	return decodeBodyLimit(w, r, v, optional, maxJSONBody)
}

// decodeBodyLimit is decodeBody with a body limit other than 1 MB.
func decodeBodyLimit(w http.ResponseWriter, r *http.Request, v any, optional bool, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if optional && errors.Is(err, io.EOF) {
			return true
		}
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "Requisição grande demais.")
		} else {
			writeError(w, http.StatusBadRequest, msgBadRequest)
		}
		return false
	}
	return true
}

// callCtx detaches agent calls from the browser request: a browser that goes away mid-call
// must not make the panel roll back work the agent already accepted. Hub.Call adds a 30 s
// deadline.
func callCtx(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }

// callError maps a Hub.Call failure to a response.
func callError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, hub.ErrNodeOffline):
		writeError(w, http.StatusServiceUnavailable, msgOffline)
	case errors.Is(err, hub.ErrTimeout):
		writeError(w, http.StatusServiceUnavailable, hub.ErrTimeout.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		internalError(w, r, err)
	case strings.HasPrefix(err.Error(), "resposta inválida da máquina"), strings.HasPrefix(err.Error(), "comando desconhecido"):
		internalError(w, r, err)
	default: // the agent's own (pt-BR) error reply
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

// ---- validation ----

// validName trims s and checks it is 1–40 runes without control characters.
func validName(s string) (string, string) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n == 0 {
		return "", "Informe um nome."
	}
	if n > 40 {
		return "", "O nome pode ter no máximo 40 caracteres."
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", "O nome não pode ter caracteres de controle."
	}
	return s, ""
}
