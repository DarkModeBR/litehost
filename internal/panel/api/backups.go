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
	"litehost/internal/protocol"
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
	var spe *backups.SitePortError
	switch {
	case errors.As(err, &spe):
		writeError(w, http.StatusConflict, spe.Error())
	case errors.Is(err, backups.ErrBusy):
		writeError(w, http.StatusConflict, msgJobBusy)
	case errors.Is(err, backups.ErrBotOffline):
		writeError(w, http.StatusServiceUnavailable, msgOffline)
	case errors.Is(err, backups.ErrNoTarget), errors.Is(err, backups.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, backups.ErrNotFound), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, backups.ErrNotFound.Error())
	case errors.Is(err, backups.ErrRunning), errors.Is(err, backups.ErrNotReady), errors.Is(err, backups.ErrInUse),
		errors.Is(err, backups.ErrNoRAM):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, backups.ErrNodeNotFound), errors.Is(err, backups.ErrSameNode):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, backups.ErrTargetOffline), errors.Is(err, backups.ErrBotNodeDown), errors.Is(err, backups.ErrSourceOffline):
		writeError(w, http.StatusServiceUnavailable, err.Error())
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
		h.Set("Content-Security-Policy", downloadCSP)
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

// restoreBot is POST /api/bots/{id}/restore. With {"backupId","nodeId"} it restores one of
// the bot's backups on nodeId ("" = the bot's machine) in the background: 202, progress as
// bot.job events (job "restore"). Without a body it is the older "restaurar versão anterior"
// (the code the agent kept before the last update).
func (s *server) restoreBot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BackupID string `json:"backupId"`
		NodeID   string `json:"nodeId"`
	}
	if !decodeOptionalJSON(w, r, &body) {
		return
	}
	if body.BackupID == "" {
		if body.NodeID != "" { // only a backup can be restored on another machine
			writeError(w, http.StatusBadRequest, "Escolha o backup a restaurar.")
			return
		}
		s.botAction(protocol.TypeRestore)(w, r)
		return
	}
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	if body.NodeID != "" && !protocol.ValidBotID(body.NodeID) {
		writeError(w, http.StatusBadRequest, backups.ErrNodeNotFound.Error())
		return
	}
	if err := s.bk.StartRestore(b.ID, body.BackupID, body.NodeID); err != nil {
		jobError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "job": "restore"})
}

// moveBot is POST /api/bots/{id}/move {"nodeId"}: takes the bot and its data to another
// machine in the background: 202, progress as bot.job events (job "move").
func (s *server) moveBot(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	var body struct {
		NodeID string `json:"nodeId"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if !protocol.ValidBotID(body.NodeID) {
		writeError(w, http.StatusBadRequest, "Escolha a máquina de destino.")
		return
	}
	if err := s.bk.StartMove(b.ID, body.NodeID); err != nil {
		jobError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "job": "move"})
}

// jobError answers a restore/move that could not start.
func jobError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) { // the bot went away under us
		writeError(w, http.StatusNotFound, msgBotNotFound)
		return
	}
	backupError(w, r, err)
}

// quickLock holds the bot for a quick command to its machine (start, stop, settings, env;
// jobs.TryQuick): it answers 409 while a restore or move runs and keeps one from starting
// until unlock. The bot is read again under it, since a move that just ended changed its
// machine.
func (s *server) quickLock(w http.ResponseWriter, r *http.Request, b store.Bot) (store.Bot, func(), bool) {
	unlock, ok := s.job.TryQuick(b.ID)
	if !ok {
		writeError(w, http.StatusConflict, msgJobBusy)
		return b, nil, false
	}
	nb, err := s.st.GetBot(b.ID)
	if errors.Is(err, store.ErrNotFound) {
		unlock()
		writeError(w, http.StatusNotFound, msgBotNotFound)
		return b, nil, false
	}
	if err != nil {
		unlock()
		internalError(w, r, err)
		return b, nil, false
	}
	return nb, unlock, true
}
