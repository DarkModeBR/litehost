package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"litehost/internal/panel/backups"
	"litehost/internal/panel/store"
)

const (
	warnNoSafeCopy    = "Nenhuma cópia segura em outra conta"
	warnHolderOffline = "A máquina que guarda as cópias está offline"
)

type backupView struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Size        int64  `json:"size"`
	CreatedAt   int64  `json:"createdAt"` // unix seconds
	NodeID      string `json:"nodeId"`
	NodeName    string `json:"nodeName"`
	Available   bool   `json:"available"`   // ok and its holder is online: can be downloaded/restored
	SameAccount bool   `json:"sameAccount"` // the holder is the bot's machine or in its account (now)
	Error       string `json:"error"`
}

func (s *server) viewBackup(bk store.Backup, botNode store.Node, nodes map[string]store.Node) backupView {
	holder, known := nodes[bk.NodeID]
	v := backupView{ID: bk.ID, Kind: bk.Kind, Status: bk.Status, Size: bk.Size, CreatedAt: bk.CreatedAt.Unix(),
		NodeID: bk.NodeID, NodeName: holder.Name, Error: bk.Error, SameAccount: bk.SameAccount}
	if known {
		v.SameAccount = !backups.SafeHolder(botNode, holder)
	}
	v.Available = bk.Status == store.BackupOK && known && s.hub.Online(bk.NodeID)
	return v
}

// backupWarning: the newest good copy is on a machine that is offline, or no available copy
// is away from the bot's machine and account.
func backupWarning(views []backupView) string {
	var ok []backupView
	for _, v := range views {
		if v.Status == store.BackupOK {
			ok = append(ok, v)
		}
	}
	if len(ok) == 0 {
		return ""
	}
	if !ok[0].Available {
		return warnHolderOffline
	}
	for _, v := range ok {
		if v.Available && !v.SameAccount {
			return ""
		}
	}
	return warnNoSafeCopy
}

func (s *server) nodesByID() (map[string]store.Node, error) {
	nodes, err := s.st.ListNodes()
	if err != nil {
		return nil, err
	}
	out := make(map[string]store.Node, len(nodes))
	for _, n := range nodes {
		out[n.ID] = n
	}
	return out, nil
}

func botNodeOf(b store.Bot, nodes map[string]store.Node) store.Node {
	if n, ok := nodes[b.NodeID]; ok {
		return n
	}
	return store.Node{ID: b.NodeID}
}

func (s *server) listBackups(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	list, err := s.st.ListBackups(b.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	nodes, err := s.nodesByID()
	if err != nil {
		internalError(w, r, err)
		return
	}
	botNode := botNodeOf(b, nodes)
	views := make([]backupView, 0, len(list))
	for _, bk := range list {
		views = append(views, s.viewBackup(bk, botNode, nodes))
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": views, "warning": backupWarning(views)})
}

// backupError maps a backups.Service failure to a response.
func backupError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, backups.ErrBusy):
		writeError(w, http.StatusConflict, msgJobBusy)
	case errors.Is(err, backups.ErrBotOffline):
		writeError(w, http.StatusServiceUnavailable, msgOffline)
	case errors.Is(err, backups.ErrNoTarget), errors.Is(err, backups.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, backups.ErrNotFound), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, backups.ErrNotFound.Error())
	case errors.Is(err, backups.ErrRunning), errors.Is(err, backups.ErrNotReady), errors.Is(err, backups.ErrInUse):
		writeError(w, http.StatusConflict, err.Error())
	default:
		callError(w, r, err)
	}
}

// startBackup begins a manual backup in the background (202); progress arrives as bot.job.
func (s *server) startBackup(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	rec, err := s.bk.Start(b.ID, store.BackupManual)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, msgBotNotFound)
		return
	}
	if err != nil {
		backupError(w, r, err)
		return
	}
	nodes, err := s.nodesByID()
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"backup": s.viewBackup(rec, botNodeOf(b, nodes), nodes)})
}

// countingWriter sets the download headers on the first byte, so a failure before it can
// still be answered as JSON.
type countingWriter struct {
	w      http.ResponseWriter
	n      int64
	header func()
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.n == 0 && len(p) > 0 && c.header != nil {
		c.header()
		c.header = nil
	}
	k, err := c.w.Write(p)
	c.n += int64(k)
	return k, err
}

// backupFileName is "<bot>-<AAAA-MM-DD-HHMM>.zip": the bot's name reduced to [a-z0-9-] (its
// id when nothing is left) and the backup's local time.
func backupFileName(name, id string, at time.Time) string {
	var sb strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			dash = false
		} else if !dash && sb.Len() > 0 {
			sb.WriteByte('-')
			dash = true
		}
		if sb.Len() >= 40 {
			break
		}
	}
	base := strings.Trim(sb.String(), "-")
	if base == "" {
		base = id
	}
	return fmt.Sprintf("%s-%s.zip", base, at.Local().Format("2006-01-02-1504"))
}

func (s *server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	rec, err := s.bk.Get(b.ID, r.PathValue("bid"))
	if err != nil {
		backupError(w, r, err)
		return
	}
	cw := &countingWriter{w: w, header: func() {
		h := w.Header()
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Disposition", `attachment; filename="`+backupFileName(b.Name, b.ID, rec.CreatedAt)+`"`)
		h.Set("Content-Length", strconv.FormatInt(rec.Size, 10))
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
	}}
	err = s.bk.Download(r.Context(), b.ID, rec.ID, cw)
	if err == nil {
		return
	}
	if cw.n > 0 { // the zip is half sent: drop the connection so it can't pass for a whole file
		panic(http.ErrAbortHandler)
	}
	backupError(w, r, err)
}

func (s *server) deleteBackup(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	pending, err := s.bk.Delete(callCtx(r), b.ID, r.PathValue("bid"))
	if err != nil {
		backupError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "pending": pending})
}
