package api

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

// agentDownload serves a bot's zip to the agent of the node that bot belongs to (and only
// to it): the bearer token identifies the node.
func (s *server) agentDownload(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		writeError(w, http.StatusUnauthorized, "Não autenticado.")
		return
	}
	node, err := s.st.NodeByTokenHash(auth.HashToken(tok))
	if errors.Is(err, store.ErrNotFound) {
		slog.Warn("download com token de máquina inválido", "remote", auth.ClientIP(r))
		writeError(w, http.StatusUnauthorized, "Não autenticado.")
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	botID := r.PathValue("botId")
	if !protocol.ValidBotID(botID) {
		writeError(w, http.StatusForbidden, "Acesso negado.")
		return
	}
	bot, err := s.st.GetBot(botID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		internalError(w, r, err)
		return
	}
	if err != nil || bot.NodeID != node.ID {
		slog.Warn("máquina pediu zip de bot que não é dela", "node", node.ID, "bot", botID)
		writeError(w, http.StatusForbidden, "Acesso negado.")
		return
	}
	f, err := os.Open(s.up.BotZip(botID))
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "O zip deste bot não foi encontrado.")
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}
