package api

import (
	"errors"
	"log/slog"
	"net/http"
	"os"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/store"
	"litehost/internal/panel/uploads"
	"litehost/internal/protocol"
)

// jobEvent tells the browsers how a long bot operation is going ("bot.job").
func (s *server) jobEvent(b store.Bot, job, phase, msg string, bytes int64) {
	s.hub.Broadcast(hub.Event{Type: "bot.job", NodeID: b.NodeID, BotID: b.ID, Job: job, Phase: phase, Message: msg, Bytes: bytes})
}

type versionView struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	Size      int64  `json:"size"`
	FileCount int    `json:"fileCount"`
	Current   bool   `json:"current"`
	// Available is false when the version's zip is not on the panel's disk (the panel was
	// recovered from a panel backup, which does not carry the zips): it can't be applied.
	Available bool `json:"available"`
}

// msgVersionGone answers a preview or rollback of a version whose zip is gone (410).
const msgVersionGone = "O arquivo desta versão não está disponível neste painel (o painel foi recuperado de um backup, que não guarda os zips das versões). Para voltar a esse código, envie o zip de novo por Atualizar."

// versionAvailable reports whether the version's zip is on disk.
func (s *server) versionAvailable(botID, versionID string) bool {
	p := s.up.VersionPath(botID, versionID)
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func (s *server) listVersions(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	vs, err := s.st.ListVersions(b.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	out := make([]versionView, 0, len(vs))
	for _, v := range vs {
		out = append(out, versionView{ID: v.ID, CreatedAt: v.CreatedAt.Unix(), Size: v.Size, FileCount: v.FileCount,
			Current: v.Current, Available: s.versionAvailable(b.ID, v.ID)})
	}
	writeJSON(w, http.StatusOK, out)
}

// loadVersion reads the bot and the version named by the path, answering 404 when either is absent.
func (s *server) loadVersion(w http.ResponseWriter, r *http.Request) (store.Bot, store.Version, bool) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return b, store.Version{}, false
	}
	vid := r.PathValue("vid")
	if !uploads.ValidVersionID(vid) {
		writeError(w, http.StatusNotFound, msgVersionNotFound)
		return b, store.Version{}, false
	}
	v, err := s.st.GetVersion(b.ID, vid)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, msgVersionNotFound)
		return b, v, false
	}
	if err != nil {
		internalError(w, r, err)
		return b, v, false
	}
	return b, v, true
}

const msgVersionNotFound = "Versão não encontrada."

// oldAgent answers 409 when the bot's machine is online with an agent that does not honour a
// deploy's or preview's versionId (it would silently use the current zip instead).
func (s *server) oldAgent(w http.ResponseWriter, b store.Bot) bool {
	if s.hub.Online(b.NodeID) && !s.hub.Supports(b.NodeID, protocol.CapVersions) {
		writeError(w, http.StatusConflict, protocol.MsgOldAgent)
		return true
	}
	return false
}

// previewVersion answers what POST /update/preview answers, for a stored version.
func (s *server) previewVersion(w http.ResponseWriter, r *http.Request) {
	b, v, ok := s.loadVersion(w, r)
	if !ok || s.oldAgent(w, b) {
		return
	}
	l, err := s.up.OpenVersion(b.ID, v.ID)
	if errors.Is(err, uploads.ErrNoVersionZip) {
		writeError(w, http.StatusGone, msgVersionGone)
		return
	}
	if err != nil {
		var ie *uploads.InputError
		if errors.As(err, &ie) {
			writeError(w, http.StatusBadRequest, ie.Msg)
		} else {
			internalError(w, r, err)
		}
		return
	}
	res, ok := detectOr400(w, r, l)
	if !ok {
		return
	}
	var out protocol.PreviewUpdateResp
	if err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypePreviewUpdate,
		protocol.PreviewUpdateReq{BotID: b.ID, ZipFiles: l.Paths(), VersionID: v.ID}, &out); err != nil {
		callError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conflicts": nonNil(out.Conflicts),
		"conflictCount": max(out.ConflictCount, len(out.Conflicts)),
		"dataFileCount": max(out.DataFileCount, len(out.DataFiles)), "detection": viewDetection(res)})
}

// applyVersion rolls the bot's code back (or forward) to a stored version: an update deploy
// from that zip, which keeps the bot's data. The version becomes current once the agent accepts it.
func (s *server) applyVersion(w http.ResponseWriter, r *http.Request) {
	b, v, ok := s.loadVersion(w, r)
	if !ok {
		return
	}
	var body struct {
		Overwrite  []string `json:"overwrite"`
		ReplaceAll bool     `json:"replaceAll"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if !validOverwrite(w, body.Overwrite) {
		return
	}
	unlock, locked := s.job.TryLock(b.ID, "rollback")
	if !locked {
		writeError(w, http.StatusConflict, msgJobBusy)
		return
	}
	defer unlock()
	if !s.hub.Online(b.NodeID) {
		writeError(w, http.StatusServiceUnavailable, msgOffline)
		return
	}
	if s.oldAgent(w, b) {
		return
	}
	if !s.versionAvailable(b.ID, v.ID) {
		writeError(w, http.StatusGone, msgVersionGone)
		return
	}
	env, err := s.st.AgentEnv(b)
	if err != nil {
		internalError(w, r, err)
		return
	}
	prev := b.Status
	if err := s.st.SetBotStatus(b.ID, protocol.StatusInstalling); err != nil {
		internalError(w, r, err)
		return
	}
	s.hub.ClearInstallLog(b.ID)
	s.jobEvent(b, "rollback", "running", "Voltando para a versão escolhida…", 0)
	err = s.hub.Call(callCtx(r), b.NodeID, protocol.TypeDeploy, protocol.DeployReq{Spec: specOf(b), Env: env,
		Mode: "update", Overwrite: body.Overwrite, ReplaceAll: body.ReplaceAll, VersionID: v.ID}, nil)
	if err != nil {
		if serr := s.st.SetBotStatus(b.ID, prev); serr != nil {
			slog.Error("falha ao restaurar status do bot", "bot", b.ID, "error", serr.Error())
		}
		s.jobEvent(b, "rollback", "failed", err.Error(), 0)
		callError(w, r, err)
		return
	}
	if err := s.st.SetCurrentVersion(b.ID, v.ID); err != nil {
		s.jobEvent(b, "rollback", "failed", msgInternal, 0)
		internalError(w, r, err)
		return
	}
	s.jobEvent(b, "rollback", "done", "Versão restaurada.", 0)
	b.Status = protocol.StatusInstalling
	if nb, err := s.st.GetBot(b.ID); err == nil {
		b = nb
	}
	s.writeBot(w, r, http.StatusOK, b)
}
