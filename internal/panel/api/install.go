package api

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"litehost/internal/panel/assets"
)

// installScript serves the agent install script. No auth: it holds no secret (the token is
// passed to it as $1 by the person installing).
func (s *server) installScript(w http.ResponseWriter, r *http.Request) {
	script, err := assets.AgentScript(s.cfg.Origin)
	if err != nil {
		internalError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/x-shellscript; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(script))
}

// installBinary serves the embedded linux/amd64 agent.
func (s *server) installBinary(w http.ResponseWriter, r *http.Request) {
	bin, err := assets.AgentBinary()
	if errors.Is(err, assets.ErrNoAgentBinary) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		slog.Error("falha ao ler o binário do agente", "error", err.Error())
		writeError(w, http.StatusInternalServerError, msgInternal)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(bin)))
	if r.Method == http.MethodHead {
		return
	}
	http.ServeContent(w, r, "litehost-agent", time.Time{}, bytes.NewReader(bin))
}
