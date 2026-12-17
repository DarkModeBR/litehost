package api

import (
	"errors"
	"net/http"
	"time"

	"litehost/internal/panel/panelbackup"
)

// The panel's own backup (Configurações → Backup do painel): its status, "Fazer agora" and
// "Baixar agora". The zip holds the key that opens the bots' variables, so every route needs
// the session.

const msgPanelBackupOff = "O backup do painel não está disponível neste painel."

// panelBackupView is a Status with the machine's current name and whether it is online now
// (an offline holder's copy can't be fetched until it is back).
type panelBackupView struct {
	At        int64  `json:"at"`
	NodeID    string `json:"nodeId"`
	NodeName  string `json:"nodeName"`
	Size      int64  `json:"size"`
	Error     string `json:"error"`
	Available bool   `json:"available"`
}

func (s *server) panelBackupView(st panelbackup.Status, found bool) *panelBackupView {
	if !found {
		return nil
	}
	v := &panelBackupView{At: st.At, NodeID: st.NodeID, NodeName: st.NodeName, Size: st.Size, Error: st.Error}
	if st.NodeID != "" {
		if nodes, err := s.nodesByID(); err == nil {
			if n, ok := nodes[st.NodeID]; ok {
				v.NodeName = n.Name
			}
		}
		v.Available = st.Error == "" && s.hub.Online(st.NodeID)
	}
	return v
}

// panelBackupStatus is GET /api/panel-backup: {"last": view|null, "lastOk": view|null,
// "running": bool}. last is the latest attempt (error set when it failed), lastOk the latest
// successful copy.
func (s *server) panelBackupStatus(w http.ResponseWriter, r *http.Request) {
	if s.pb == nil {
		writeError(w, http.StatusServiceUnavailable, msgPanelBackupOff)
		return
	}
	last, found, err := s.pb.Last()
	if err != nil {
		internalError(w, r, err)
		return
	}
	ok, okFound, err := s.pb.LastOK()
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"last": s.panelBackupView(last, found), "lastOk": s.panelBackupView(ok, okFound), "running": s.pb.Running(),
	})
}

// startPanelBackup is POST /api/panel-backup: 202 {"ok":true}; progress arrives as
// "panel.backup" events. 409 while one runs, 503 when no other machine can keep it.
func (s *server) startPanelBackup(w http.ResponseWriter, r *http.Request) {
	if s.pb == nil {
		writeError(w, http.StatusServiceUnavailable, msgPanelBackupOff)
		return
	}
	switch err := s.pb.Start(); {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
	case errors.Is(err, panelbackup.ErrRunning):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, panelbackup.ErrNoTarget):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		internalError(w, r, err)
	}
}

// downloadPanelBackup is GET /api/panel-backup/download: a fresh snapshot of the panel,
// streamed as litehost-painel-<AAAA-MM-DD>.zip. With probe=1 it only checks that it would
// start ({} or the JSON error), so the page can show why before handing the browser a link.
// A failure after the first byte drops the connection, so a cut zip can't pass for a whole one.
func (s *server) downloadPanelBackup(w http.ResponseWriter, r *http.Request) {
	if s.pb == nil {
		writeError(w, http.StatusServiceUnavailable, msgPanelBackupOff)
		return
	}
	if err := s.pb.CheckDownload(); err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, panelbackup.ErrBusyDownload) {
			code = http.StatusConflict // a panel backup is running: the download would only wait
		}
		writeError(w, code, err.Error())
		return
	}
	if r.URL.Query().Get("probe") != "" {
		writeJSON(w, http.StatusOK, struct{}{})
		return
	}
	cw := &countingWriter{w: w, header: func() {
		h := w.Header()
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Disposition", `attachment; filename="litehost-painel-`+time.Now().Format("2006-01-02")+`.zip"`)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", downloadCSP)
	}}
	err := s.pb.Download(r.Context(), cw)
	if err == nil {
		return
	}
	if cw.n > 0 {
		panic(http.ErrAbortHandler)
	}
	if r.Context().Err() != nil {
		return // the browser went away
	}
	writeError(w, http.StatusServiceUnavailable, err.Error())
}
