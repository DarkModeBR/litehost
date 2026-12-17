package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/sched"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

type nodeView struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Hostname     string     `json:"hostname"`
	AgentVersion string     `json:"agentVersion"`
	IsLocal      bool       `json:"isLocal"`
	TotalMB      int        `json:"totalMb"`
	SwapMB       int        `json:"swapMb"`
	CPUs         int        `json:"cpus"`
	IP           string     `json:"ip"`
	Description  string     `json:"description"`
	Icon         string     `json:"icon"`
	Color        string     `json:"color"`
	Account      string     `json:"account"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastSeen     *time.Time `json:"lastSeen,omitempty"`
	Online       bool       `json:"online"`
	ReservedMB   int        `json:"reservedMb"`
	FreeMB       int        `json:"freeMb"` // RAM still free for bots (same rule as placing a bot)
	BotCount     int        `json:"botCount"`
	// BackedUpBots: bots of this machine with a successful backup kept on another machine
	// (removing the machine keeps them, restorable elsewhere, unless told to drop the backups).
	BackedUpBots int               `json:"backedUpBots"`
	Metrics      *protocol.Metrics `json:"metrics,omitempty"`
}

// usage sums the reserved RAM and bot count per node.
func usage(bots []store.Bot) (reserved, count map[string]int) {
	reserved, count = map[string]int{}, map[string]int{}
	for _, b := range bots {
		reserved[b.NodeID] += b.MemoryMB
		count[b.NodeID]++
	}
	return reserved, count
}

func (s *server) viewNode(n store.Node, reserved, count map[string]int) nodeView {
	v := nodeView{ID: n.ID, Name: n.Name, Hostname: n.Hostname, AgentVersion: n.AgentVersion, IsLocal: n.IsLocal,
		TotalMB: n.TotalMB, SwapMB: n.SwapMB, CPUs: n.CPUs, IP: n.IP, Description: n.Description, Icon: n.Icon, Color: n.Color, Account: n.Account, CreatedAt: n.CreatedAt,
		Online: s.hub.Online(n.ID), ReservedMB: reserved[n.ID], BotCount: count[n.ID]}
	v.FreeMB = sched.LoadOf(n, reserved[n.ID], v.Online).Free()
	if !n.LastSeen.IsZero() {
		ls := n.LastSeen
		v.LastSeen = &ls
	}
	if m, ok := s.hub.LatestMetrics(n.ID); ok {
		v.Metrics = &m
	}
	return v
}

func (s *server) listNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.st.ListNodes()
	if err != nil {
		internalError(w, r, err)
		return
	}
	bots, err := s.st.ListBots()
	if err != nil {
		internalError(w, r, err)
		return
	}
	backed, err := s.st.BackedUpBots()
	if err != nil {
		internalError(w, r, err)
		return
	}
	reserved, count := usage(bots)
	out := make([]nodeView, 0, len(nodes))
	for _, n := range nodes {
		v := s.viewNode(n, reserved, count)
		v.BackedUpBots = backed[n.ID]
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createNode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name, msg := validName(body.Name)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	tok, hash := auth.NewToken()
	n, err := s.st.CreateNode(name, hash, false)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"node":           s.viewNode(n, nil, nil),
		"installCommand": fmt.Sprintf("curl -fsSL %s/install/agent.sh | sudo bash -s -- %s", s.cfg.Origin, tok),
	})
}

var (
	iconRe  = regexp.MustCompile(`^bi-[a-z0-9-]{1,40}$`)
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

func (s *server) updateNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !protocol.ValidBotID(id) { // node ids share the bot id format
		writeError(w, http.StatusNotFound, "Máquina não encontrada.")
		return
	}
	var body struct {
		Name        string  `json:"name"`
		Description string  `json:"description"`
		Icon        string  `json:"icon"`
		Color       string  `json:"color"`
		Account     *string `json:"account"` // required: the edit form always sends every field
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name, msg := validName(body.Name)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	desc := strings.TrimSpace(body.Description)
	if utf8.RuneCountInString(desc) > 120 || strings.IndexFunc(desc, unicode.IsControl) >= 0 {
		writeError(w, http.StatusBadRequest, "Descrição inválida (até 120 caracteres).")
		return
	}
	if !iconRe.MatchString(body.Icon) {
		writeError(w, http.StatusBadRequest, "Ícone inválido.")
		return
	}
	if !colorRe.MatchString(body.Color) {
		writeError(w, http.StatusBadRequest, "Cor inválida.")
		return
	}
	var account string
	if body.Account != nil {
		account = strings.TrimSpace(*body.Account)
	}
	if body.Account == nil || utf8.RuneCountInString(account) > 40 || strings.IndexFunc(account, unicode.IsControl) >= 0 {
		writeError(w, http.StatusBadRequest, "Conta inválida (até 40 caracteres).")
		return
	}
	n, err := s.st.UpdateNodeMeta(id, store.NodeMeta{Name: name, Description: desc, Icon: body.Icon,
		Color: strings.ToLower(body.Color), Account: account})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Máquina não encontrada.")
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	bots, err := s.st.ListBots()
	if err != nil {
		internalError(w, r, err)
		return
	}
	reserved, count := usage(bots)
	s.hub.Broadcast(hub.Event{Type: "node.updated", NodeID: id})
	writeJSON(w, http.StatusOK, s.viewNode(n, reserved, count))
}

// botsOn returns the bots that live on nodeID.
func (s *server) botsOn(nodeID string) ([]store.Bot, error) {
	bots, err := s.st.ListBots()
	if err != nil {
		return nil, err
	}
	var mine []store.Bot
	for _, b := range bots {
		if b.NodeID == nodeID {
			mine = append(mine, b)
		}
	}
	return mine, nil
}

// deleteNode removes a machine. With withBots=1 (only while it is offline: a machine that is
// gone) its bots go too, under their job locks (409 while any of them is busy). A bot with a
// successful backup kept on another machine is kept, though, without a machine, so it can
// still be restored elsewhere (Backups → Restaurar em outra máquina); the machine's row stays,
// hidden, until no bot refers to it. Only dropBackups=1 removes those bots too, with every
// backup of them on the other machines. The copies kept on the removed machine itself are
// always forgotten (they are gone with it).
func (s *server) deleteNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !protocol.ValidBotID(id) { // node ids share the bot id format
		writeError(w, http.StatusNotFound, "Máquina não encontrada.")
		return
	}
	q := r.URL.Query()
	withBots, dropBackups := q.Get("withBots") == "1", q.Get("dropBackups") == "1"
	if withBots && s.hub.Online(id) { // R28: only for a machine that is gone
		writeError(w, http.StatusConflict, "A máquina está online; apague os bots dela normalmente.")
		return
	}
	mine, err := s.botsOn(id)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if len(mine) > 0 && !withBots {
		writeError(w, http.StatusConflict, "Remova os bots desta máquina primeiro.")
		return
	}
	// Every bot of the machine is locked first: none may be in the middle of a restore or a
	// move (which would end with no copy anywhere once its row and backups vanished).
	locked := map[string]func(){}
	defer func() {
		for _, unlock := range locked {
			unlock()
		}
	}()
	for _, b := range mine {
		unlock, ok := s.job.TryLock(b.ID, "delete")
		if !ok {
			writeError(w, http.StatusConflict, msgJobBusy)
			return
		}
		locked[b.ID] = unlock
	}
	// Re-read under the locks: a job that ended meanwhile may have moved a bot away (or here).
	if mine, err = s.botsOn(id); err != nil {
		internalError(w, r, err)
		return
	}
	for _, b := range mine {
		if locked[b.ID] == nil {
			writeError(w, http.StatusConflict, msgJobBusy)
			return
		}
	}
	for _, b := range mine {
		if !dropBackups {
			keep, err := s.st.HasBackupElsewhere(b.ID, id)
			if err != nil {
				internalError(w, r, err)
				return
			}
			if keep {
				slog.Warn("máquina removida; o bot fica no painel sem máquina para ser restaurado de um backup",
					"bot", b.ID, "node", id)
				continue
			}
		}
		if err := s.forgetBot(b.ID); err != nil {
			internalError(w, r, err)
			return
		}
		s.dropBackups(r, b.ID) // with dropBackups=0 the bot has no successful backup elsewhere
		slog.Warn("bot removido do painel com a máquina offline; os arquivos podem continuar na VPS",
			"bot", b.ID, "node", id)
	}
	_, err = s.st.RemoveNode(id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Máquina não encontrada.")
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	s.hub.Disconnect(id) // the token is revoked; drop a connection that is still live
	writeOK(w)
}

// nodeLoads builds the scheduler's view of every node.
func (s *server) nodeLoads() ([]sched.NodeLoad, map[string]store.Node, error) {
	nodes, err := s.st.ListNodes()
	if err != nil {
		return nil, nil, err
	}
	bots, err := s.st.ListBots()
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]store.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	return sched.Loads(nodes, bots, s.hub.Online), byID, nil
}
