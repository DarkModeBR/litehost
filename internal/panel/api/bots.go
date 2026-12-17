package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"litehost/internal/detect"
	"litehost/internal/panel/sched"
	"litehost/internal/panel/store"
	"litehost/internal/panel/uploads"
	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

const (
	slowCallTimeout = 2 * time.Minute // Call deadline for bot.stop and bot.delete (R30)
	maxEnvKeys      = 100
	maxEnvValue     = 4096
	maxEntryBytes   = 255
	maxOverwrite    = 20000
	maxOverwriteLn  = 4096
)

// ---- views ----

type detectionView struct {
	Language          protocol.Language `json:"language"`
	Ambiguous         bool              `json:"ambiguous"`
	Entry             string            `json:"entry"`
	HeavyDeps         []string          `json:"heavyDeps"`
	SuggestedMemoryMB int               `json:"suggestedMemoryMb"`
	Warnings          []string          `json:"warnings"`
}

func viewDetection(d detect.Result) detectionView {
	return detectionView{Language: d.Language, Ambiguous: d.Ambiguous, Entry: d.Entry,
		HeavyDeps: nonNil(d.HeavyDeps), SuggestedMemoryMB: d.SuggestedMemoryMB, Warnings: nonNil(d.Warnings)}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

type botView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	// NodeRemoved: the bot's machine was removed from the panel; the bot is kept only to be
	// restored elsewhere from one of its backups (or deleted).
	NodeRemoved   bool               `json:"nodeRemoved,omitempty"`
	Language      protocol.Language  `json:"language"`
	Entry         string             `json:"entry"`
	MemoryMB      int                `json:"memoryMb"`
	Enabled       bool               `json:"enabled"`
	Status        protocol.BotStatus `json:"status"`
	DisplayStatus protocol.BotStatus `json:"displayStatus"`
	CreatedAt     time.Time          `json:"createdAt"`
	UpdatedAt     time.Time          `json:"updatedAt"`
	// CodeRestoredAt (single-bot responses only): when the backup whose code the bot runs was
	// made, if that code matches none of the kept versions (unix s; absent otherwise).
	CodeRestoredAt int64 `json:"codeRestoredAt,omitempty"`
	// Job (single-bot responses only): the long operation holding the bot now (backup,
	// restore, move, rollback, …; absent when none), so a page opened or reconnected mid-job
	// shows it without waiting for the next bot.job event.
	Job  string   `json:"job,omitempty"`
	Site siteView `json:"site"`
}

func (s *server) viewBot(b store.Bot, nodeNames map[string]string) botView {
	ds := b.Status
	if !s.hub.Online(b.NodeID) {
		ds = protocol.StatusOffline
	}
	name, listed := nodeNames[b.NodeID]
	return botView{ID: b.ID, Name: b.Name, NodeID: b.NodeID, NodeName: name, NodeRemoved: !listed, Language: b.Language,
		Entry: b.Entry, MemoryMB: b.MemoryMB, Enabled: b.Enabled, Status: b.Status, DisplayStatus: ds,
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt, Site: s.viewSite(b.Site)}
}

func (s *server) nodeNames() (map[string]string, error) {
	nodes, err := s.st.ListNodes()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(nodes))
	for _, n := range nodes {
		out[n.ID] = n.Name
	}
	return out, nil
}

// writeBot answers with the bot's view (with its node name).
func (s *server) writeBot(w http.ResponseWriter, r *http.Request, code int, b store.Bot) {
	names, err := s.nodeNames()
	if err != nil {
		internalError(w, r, err)
		return
	}
	v := s.viewBot(b, names)
	v.Job = s.job.Running(b.ID)
	if at, ok, err := s.st.CodeRestoredAt(b.ID); err != nil {
		internalError(w, r, err)
		return
	} else if ok {
		v.CodeRestoredAt = at.Unix()
	}
	writeJSON(w, code, v)
}

func specOf(b store.Bot) protocol.BotSpec {
	return protocol.BotSpec{ID: b.ID, Name: b.Name, Language: b.Language, Entry: b.Entry, MemoryMB: b.MemoryMB, Enabled: b.Enabled}
}

// ---- validation ----

func validEntry(e string) (string, string) {
	e = strings.TrimSpace(e)
	switch {
	case e == "":
		return "", "Informe o arquivo de entrada."
	case len(e) > maxEntryBytes:
		return "", "O caminho do arquivo de entrada é longo demais."
	case strings.IndexFunc(e, unicode.IsControl) >= 0:
		return "", "O arquivo de entrada é inválido."
	}
	return e, ""
}

func validMemory(mb int) string {
	if mb < 32 || mb > 900 {
		return "A memória deve ficar entre 32 e 900 MB."
	}
	return ""
}

// validEnv checks keys (R2) and values; it returns a pt-BR message naming the bad key.
func validEnv(env map[string]string) string {
	if len(env) > maxEnvKeys {
		return fmt.Sprintf("No máximo %d variáveis de ambiente.", maxEnvKeys)
	}
	for k, v := range env {
		if !protocol.ValidEnvKey(k) {
			shown := k
			if utf8.RuneCountInString(shown) > 64 {
				shown = string([]rune(shown)[:64]) + "…"
			}
			return fmt.Sprintf("Nome de variável inválido: %q. Use letras, números e _, sem começar com número.", shown)
		}
		if strings.ContainsAny(v, "\n\r\x00") {
			return fmt.Sprintf("O valor de %s não pode ter quebras de linha nem caracteres nulos.", k)
		}
		if len(v) > maxEnvValue {
			return fmt.Sprintf("O valor de %s passa de %d bytes.", k, maxEnvValue)
		}
	}
	return ""
}

// openUpload validates and opens a pending upload, answering 400 on failure.
func (s *server) openUpload(w http.ResponseWriter, r *http.Request, id string) (*zipx.Listing, bool) {
	_, l, err := s.up.Open(id)
	if err == nil {
		return l, true
	}
	var ie *uploads.InputError
	switch {
	case errors.Is(err, uploads.ErrInvalidUpload):
		writeError(w, http.StatusBadRequest, uploads.ErrInvalidUpload.Error())
	case errors.As(err, &ie):
		writeError(w, http.StatusBadRequest, ie.Msg)
	default:
		internalError(w, r, err)
	}
	return nil, false
}

// detectOr400 runs detection, answering 400 when the zip holds no project.
func detectOr400(w http.ResponseWriter, r *http.Request, l *zipx.Listing) (detect.Result, bool) {
	res, err := detect.Detect(l)
	if errors.Is(err, detect.ErrNoProject) {
		writeError(w, http.StatusBadRequest, err.Error())
		return res, false
	}
	if err != nil {
		internalError(w, r, err)
		return res, false
	}
	return res, true
}

// loadBot reads the bot named by the {id} path value, answering 404 when absent or malformed.
func (s *server) loadBot(w http.ResponseWriter, r *http.Request) (store.Bot, bool) {
	id := r.PathValue("id")
	if !protocol.ValidBotID(id) {
		writeError(w, http.StatusNotFound, msgBotNotFound)
		return store.Bot{}, false
	}
	b, err := s.st.GetBot(id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, msgBotNotFound)
		return b, false
	}
	if err != nil {
		internalError(w, r, err)
		return b, false
	}
	return b, true
}

// ---- uploads ----

func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	tooLarge := uploads.TooLargeMsg(s.cfg.MaxUploadBytes)
	limit := s.cfg.MaxUploadBytes + multipartSlack
	if r.ContentLength > limit {
		writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, `Envie o zip no campo "file".`)
		return
	}
	var mbe *http.MaxBytesError
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			writeError(w, http.StatusBadRequest, `Envie o zip no campo "file".`)
			return
		}
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, msgBadRequest)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		id, l, err := s.up.Save(part, s.cfg.MaxUploadBytes)
		part.Close()
		var ie *uploads.InputError
		switch {
		case errors.As(err, &mbe):
			writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
		case errors.As(err, &ie) && ie.TooLarge:
			writeError(w, http.StatusRequestEntityTooLarge, ie.Msg)
		case errors.As(err, &ie):
			writeError(w, http.StatusBadRequest, ie.Msg)
		case errors.Is(err, uploads.ErrReceive):
			writeError(w, http.StatusBadRequest, uploads.ErrReceive.Error())
		case err != nil:
			internalError(w, r, err)
		default:
			res, ok := detectOr400(w, r, l)
			if !ok {
				s.up.Discard(id)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"uploadId": id, "detection": viewDetection(res), "fileCount": len(l.Files)})
		}
		return
	}
}

// ---- bots ----

func (s *server) listBots(w http.ResponseWriter, r *http.Request) {
	bots, err := s.st.ListBots()
	if err != nil {
		internalError(w, r, err)
		return
	}
	names, err := s.nodeNames()
	if err != nil {
		internalError(w, r, err)
		return
	}
	out := make([]botView, 0, len(bots))
	for _, b := range bots {
		out = append(out, s.viewBot(b, names))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getBot(w http.ResponseWriter, r *http.Request) {
	if b, ok := s.loadBot(w, r); ok {
		s.writeBot(w, r, http.StatusOK, b)
	}
}

type createReq struct {
	UploadID string            `json:"uploadId"`
	Name     string            `json:"name"`
	Language protocol.Language `json:"language"`
	Entry    string            `json:"entry"`
	MemoryMB int               `json:"memoryMb"`
	NodeID   string            `json:"nodeId"`
	Env      map[string]string `json:"env"`
}

// validate normalises req; it returns a pt-BR message when something is wrong.
func (req *createReq) validate() string {
	var msg string
	if req.Name, msg = validName(req.Name); msg != "" {
		return msg
	}
	if req.Language != protocol.LangNode && req.Language != protocol.LangPython {
		return "Linguagem inválida; use node ou python."
	}
	if req.Entry, msg = validEntry(req.Entry); msg != "" {
		return msg
	}
	if msg = validMemory(req.MemoryMB); msg != "" {
		return msg
	}
	if req.NodeID != "auto" && !protocol.ValidBotID(req.NodeID) {
		return "Máquina inválida."
	}
	if req.Env == nil {
		req.Env = map[string]string{}
	}
	return validEnv(req.Env)
}

// placeBot chooses the node and inserts the bot row (status installing). It runs under
// createMu so two concurrent creations see each other's reservation.
func (s *server) placeBot(w http.ResponseWriter, r *http.Request, req createReq) (store.Bot, bool) {
	s.createMu.Lock()
	defer s.createMu.Unlock()
	loads, byID, err := s.nodeLoads()
	if err != nil {
		internalError(w, r, err)
		return store.Bot{}, false
	}
	nodeID := req.NodeID
	if nodeID == "auto" {
		id, fits, err := sched.PickNode(loads, req.MemoryMB)
		if errors.Is(err, sched.ErrNoNodesOnline) {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return store.Bot{}, false
		}
		if err != nil {
			internalError(w, r, err)
			return store.Bot{}, false
		}
		if !fits {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "Nenhuma máquina tem RAM livre suficiente.", "needsChoice": true})
			return store.Bot{}, false
		}
		nodeID = id
	} else if _, ok := byID[nodeID]; !ok {
		writeError(w, http.StatusBadRequest, "Máquina não encontrada.")
		return store.Bot{}, false
	} else if !s.hub.Online(nodeID) {
		writeError(w, http.StatusServiceUnavailable, msgOffline)
		return store.Bot{}, false
	}
	b := store.Bot{Name: req.Name, NodeID: nodeID, Language: req.Language, Entry: req.Entry,
		MemoryMB: req.MemoryMB, Enabled: true, Status: protocol.StatusInstalling}
	for i := 0; i < 5 && b.ID == ""; i++ {
		id := protocol.NewBotID()
		if _, err := s.st.GetBot(id); errors.Is(err, store.ErrNotFound) {
			b.ID = id
		} else if err != nil {
			internalError(w, r, err)
			return store.Bot{}, false
		}
	}
	if b.ID == "" {
		internalError(w, r, errors.New("não consegui gerar um id de bot livre"))
		return store.Bot{}, false
	}
	if err := s.st.CreateBot(b); err != nil {
		internalError(w, r, err)
		return store.Bot{}, false
	}
	return b, true
}

// dropBot undoes a failed creation: row (env cascades), promoted zip and install log.
func (s *server) dropBot(id string) {
	if err := s.st.DeleteBot(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Error("falha ao desfazer criação do bot", "bot", id, "error", err.Error())
	}
	if err := s.up.RemoveBot(id); err != nil {
		slog.Error("falha ao remover zips do bot", "bot", id, "error", err.Error())
	}
	s.hub.ClearInstallLog(id)
}

func (s *server) createBot(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if !decodeJSON(w, r, &req) {
		return
	}
	if !uploads.ValidID(req.UploadID) {
		writeError(w, http.StatusBadRequest, uploads.ErrInvalidUpload.Error())
		return
	}
	if msg := req.validate(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if _, ok := s.openUpload(w, r, req.UploadID); !ok {
		return
	}
	b, ok := s.placeBot(w, r, req)
	if !ok {
		return
	}
	unlock, locked := s.job.TryLock(b.ID, "deploy")
	if !locked { // a brand-new bot id cannot be busy
		s.dropBot(b.ID)
		writeError(w, http.StatusConflict, msgJobBusy)
		return
	}
	defer unlock()
	if err := s.st.SetEnv(b.ID, req.Env); err != nil {
		s.dropBot(b.ID)
		internalError(w, r, err)
		return
	}
	if _, err := s.up.Promote(req.UploadID, b.ID); err != nil {
		s.dropBot(b.ID)
		if errors.Is(err, uploads.ErrInvalidUpload) {
			writeError(w, http.StatusBadRequest, err.Error())
		} else {
			internalError(w, r, err)
		}
		return
	}
	s.hub.ClearInstallLog(b.ID)
	err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypeDeploy,
		protocol.DeployReq{Spec: specOf(b), Env: store.WithSitePort(req.Env, b), Mode: "create"}, nil)
	if err != nil {
		// The machine may have begun the bot (e.g. the call timed out): its copy is
		// tombstoned before the record goes, and deleted now or when the machine reconnects.
		s.tombstone(b.ID, b.NodeID)
		s.dropBot(b.ID)
		unlock() // dropCopy takes the bot's lock itself
		go s.dropCopy(b.ID, b.NodeID)
		callError(w, r, err)
		return
	}
	if nb, err := s.st.GetBot(b.ID); err == nil { // the agent may already have reported a status
		b = nb
	}
	s.writeBot(w, r, http.StatusCreated, b)
}

func (s *server) botAction(typ string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := s.loadBot(w, r)
		if !ok {
			return
		}
		b, unlock, ok := s.quickLock(w, r, b)
		if !ok {
			return
		}
		defer unlock()
		ctx := callCtx(r)
		switch typ {
		case protocol.TypeRestore: // the restore reinstalls: start its install log afresh (M8)
			s.hub.ClearInstallLog(b.ID)
		case protocol.TypeStop: // a slow systemctl stop must not report a false error (R30)
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, slowCallTimeout)
			defer cancel()
		}
		if err := s.hub.Call(ctx, b.NodeID, typ, protocol.BotRef{BotID: b.ID}, nil); err != nil {
			callError(w, r, err)
			return
		}
		// Mirror the agent: start/restart enable the bot, stop disables it.
		enabled := b.Enabled
		switch typ {
		case protocol.TypeStart, protocol.TypeRestart:
			enabled = true
		case protocol.TypeStop:
			enabled = false
		}
		if enabled != b.Enabled {
			// Only the flag: a settings PATCH that landed during the Call must not be reverted (M5).
			err := s.st.SetBotEnabled(b.ID, enabled)
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, msgBotNotFound)
				return
			}
			if err != nil {
				internalError(w, r, err)
				return
			}
		}
		writeOK(w)
	}
}

// tombstone marks the copy of a bot on nodeID for deletion when that machine reconnects (the
// hub deletes it then); failures are only logged.
func (s *server) tombstone(botID, nodeID string) {
	if _, err := s.st.AddTombstone(botID, nodeID); err != nil {
		slog.Error("falha ao marcar a cópia do bot para remoção", "bot", botID, "node", nodeID, "error", err.Error())
	}
}

// dropCopy deletes a tombstoned copy of a bot right away when its machine is online, clearing
// the tombstone if that worked (otherwise the hub retries when the machine reconnects).
func (s *server) dropCopy(botID, nodeID string) {
	if !s.hub.Online(nodeID) {
		return
	}
	unlock, ok := s.job.TryLock(botID, "cleanup")
	if !ok {
		return
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), slowCallTimeout)
	defer cancel()
	if err := s.hub.Call(ctx, nodeID, protocol.TypeDelete, protocol.BotRef{BotID: botID}, nil); err != nil {
		slog.Warn("falha ao remover a cópia do bot; nova tentativa quando a máquina reconectar", "bot", botID, "node", nodeID, "error", err.Error())
		return
	}
	if err := s.st.DeleteTombstone(botID, nodeID); err != nil {
		slog.Warn("falha ao apagar marca de remoção do bot", "bot", botID, "node", nodeID, "error", err.Error())
	}
}

// forgetBot removes everything the panel keeps for a bot: row (env cascades), zip, install log.
func (s *server) forgetBot(id string) error {
	if err := s.st.DeleteBot(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err := s.up.RemoveBot(id); err != nil {
		slog.Warn("falha ao remover zips do bot", "bot", id, "error", err.Error())
	}
	s.hub.ClearInstallLog(id)
	return nil
}

// dropBackups removes every backup of a deleted bot from the machines that hold them (or
// leaves them marked for removal until those machines come back). Failures are only logged.
func (s *server) dropBackups(r *http.Request, botID string) {
	if err := s.bk.DeleteAllForBot(callCtx(r), botID); err != nil {
		slog.Error("falha ao apagar os backups do bot", "bot", botID, "error", err.Error())
	}
}

func (s *server) deleteBot(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	unlock, locked := s.job.TryLock(b.ID, "delete")
	if !locked {
		writeError(w, http.StatusConflict, msgJobBusy)
		return
	}
	defer unlock()
	if r.URL.Query().Get("force") == "1" { // R28: only for a machine that is gone
		if s.hub.Online(b.NodeID) {
			writeError(w, http.StatusConflict, "A máquina está online; apague o bot normalmente.")
			return
		}
		// Its files stay on the machine until it reconnects: the hub deletes them then.
		if _, err := s.st.AddTombstone(b.ID, b.NodeID); err != nil {
			internalError(w, r, err)
			return
		}
		if err := s.forgetBot(b.ID); err != nil {
			internalError(w, r, err)
			return
		}
		s.dropBackups(r, b.ID)
		slog.Warn("bot removido do painel com a máquina offline; os arquivos serão apagados quando ela reconectar",
			"bot", b.ID, "node", b.NodeID)
		writeOK(w)
		return
	}
	ctx, cancel := context.WithTimeout(callCtx(r), slowCallTimeout) // RemoveAll can be slow (R30)
	defer cancel()
	if err := s.hub.Call(ctx, b.NodeID, protocol.TypeDelete, protocol.BotRef{BotID: b.ID}, nil); err != nil {
		callError(w, r, err)
		return
	}
	if err := s.forgetBot(b.ID); err != nil {
		internalError(w, r, err)
		return
	}
	s.dropBackups(r, b.ID)
	writeOK(w)
}

func (s *server) patchBot(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	var body struct {
		Name     *string `json:"name"`
		MemoryMB *int    `json:"memoryMb"`
		Entry    *string `json:"entry"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	b, unlock, ok := s.quickLock(w, r, b)
	if !ok {
		return
	}
	defer unlock()
	var msg string
	if body.Name != nil {
		if b.Name, msg = validName(*body.Name); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	if body.Entry != nil {
		if b.Entry, msg = validEntry(*body.Entry); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	if body.MemoryMB != nil {
		if msg = validMemory(*body.MemoryMB); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		b.MemoryMB = *body.MemoryMB
	}
	if err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypeSetConfig, protocol.SetConfigReq{Spec: specOf(b)}, nil); err != nil {
		callError(w, r, err)
		return
	}
	if err := s.st.UpdateBot(b); err != nil {
		internalError(w, r, err)
		return
	}
	s.writeBot(w, r, http.StatusOK, b)
}

func (s *server) getEnv(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	env, err := s.st.GetEnv(b.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, env)
}

func (s *server) putEnv(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	var env map[string]string
	if !decodeJSON(w, r, &env) {
		return
	}
	if env == nil {
		env = map[string]string{}
	}
	if msg := validEnv(env); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	b, unlock, ok := s.quickLock(w, r, b)
	if !ok {
		return
	}
	defer unlock()
	// The bot's site, when on, sets PORT; the user's own value stays stored for when it is off.
	if err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypeSetEnv, protocol.SetEnvReq{BotID: b.ID, Env: store.WithSitePort(env, b)}, nil); err != nil {
		callError(w, r, err)
		return
	}
	if err := s.st.SetEnv(b.ID, env); err != nil {
		internalError(w, r, err)
		return
	}
	writeOK(w)
}

func (s *server) previewUpdate(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	var body struct {
		UploadID string `json:"uploadId"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	l, ok := s.openUpload(w, r, body.UploadID)
	if !ok {
		return
	}
	res, ok := detectOr400(w, r, l)
	if !ok {
		return
	}
	var out protocol.PreviewUpdateResp
	if err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypePreviewUpdate,
		protocol.PreviewUpdateReq{BotID: b.ID, ZipFiles: l.Paths()}, &out); err != nil {
		callError(w, r, err)
		return
	}
	// The lists are capped by the agent (M4); an older agent sends no counts.
	writeJSON(w, http.StatusOK, map[string]any{"conflicts": nonNil(out.Conflicts),
		"conflictCount": max(out.ConflictCount, len(out.Conflicts)),
		"dataFileCount": max(out.DataFileCount, len(out.DataFiles)), "detection": viewDetection(res)})
}

// validOverwrite checks the list of data files the user chose to overwrite, answering 400 if bad.
func validOverwrite(w http.ResponseWriter, overwrite []string) bool {
	if len(overwrite) > maxOverwrite {
		writeError(w, http.StatusBadRequest, "Arquivos demais para sobrescrever.")
		return false
	}
	for _, p := range overwrite {
		if p == "" || len(p) > maxOverwriteLn || strings.ContainsRune(p, 0) {
			writeError(w, http.StatusBadRequest, "Caminho inválido na lista de arquivos a sobrescrever.")
			return false
		}
	}
	return true
}

func (s *server) updateBot(w http.ResponseWriter, r *http.Request) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return
	}
	var body struct {
		UploadID   string   `json:"uploadId"`
		Overwrite  []string `json:"overwrite"`
		ReplaceAll bool     `json:"replaceAll"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if !validOverwrite(w, body.Overwrite) {
		return
	}
	if _, ok := s.openUpload(w, r, body.UploadID); !ok {
		return
	}
	unlock, locked := s.job.TryLock(b.ID, "deploy")
	if !locked {
		writeError(w, http.StatusConflict, msgJobBusy)
		return
	}
	defer unlock()
	if !s.hub.Online(b.NodeID) { // don't replace the zip for nothing
		writeError(w, http.StatusServiceUnavailable, msgOffline)
		return
	}
	env, err := s.st.AgentEnv(b)
	if err != nil {
		internalError(w, r, err)
		return
	}
	prev := b.Status
	if _, err := s.up.Promote(body.UploadID, b.ID); err != nil {
		if errors.Is(err, uploads.ErrInvalidUpload) {
			writeError(w, http.StatusBadRequest, err.Error())
		} else {
			internalError(w, r, err)
		}
		return
	}
	if err := s.st.SetBotStatus(b.ID, protocol.StatusInstalling); err != nil {
		internalError(w, r, err)
		return
	}
	s.hub.ClearInstallLog(b.ID)
	err = s.hub.Call(callCtx(r), b.NodeID, protocol.TypeDeploy, protocol.DeployReq{Spec: specOf(b), Env: env,
		Mode: "update", Overwrite: body.Overwrite, ReplaceAll: body.ReplaceAll}, nil)
	if err != nil {
		if serr := s.st.SetBotStatus(b.ID, prev); serr != nil {
			slog.Error("falha ao restaurar status do bot", "bot", b.ID, "error", serr.Error())
		}
		callError(w, r, err)
		return
	}
	b.Status = protocol.StatusInstalling
	if nb, err := s.st.GetBot(b.ID); err == nil {
		b = nb
	}
	s.writeBot(w, r, http.StatusOK, b)
}

func (s *server) installLog(w http.ResponseWriter, r *http.Request) {
	if b, ok := s.loadBot(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"lines": s.hub.InstallLog(b.ID)})
	}
}
