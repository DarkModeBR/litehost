package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// extraNode adds a machine with the given account and returns it with its agent token.
func (f *fixture) extraNode(name, account string) (store.Node, string) {
	f.t.Helper()
	tok, hash := auth.NewToken()
	n, err := f.st.CreateNode(name, hash, false)
	if err != nil {
		f.t.Fatal(err)
	}
	n, err = f.st.UpdateNodeMeta(n.ID, store.NodeMeta{Name: name, Icon: "bi-hdd-rack", Color: "#a3a3a3", Account: account})
	if err != nil {
		f.t.Fatal(err)
	}
	return n, tok
}

func (f *fixture) setAccount(n store.Node, account string) {
	f.t.Helper()
	if _, err := f.st.UpdateNodeMeta(n.ID, store.NodeMeta{Name: n.Name, Icon: n.Icon, Color: n.Color, Account: account}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) okBackup(id, botID, nodeID, kind string, size int64, at time.Time) {
	f.t.Helper()
	if err := f.st.CreateBackup(store.Backup{ID: id, BotID: botID, NodeID: nodeID, Kind: kind, CreatedAt: at}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.FinishBackup(id, size, ""); err != nil {
		f.t.Fatal(err)
	}
}

// storeAgent is a fake agent that streams archive for "archive" tunnels, keeps store-put
// bytes, serves them on store-get, and records backup.delete requests.
type storeAgent struct {
	f       *fixture
	token   string
	archive []byte

	mu      sync.Mutex
	stored  map[string][]byte
	puts    map[string]chan struct{}
	deletes []protocol.BackupDeleteReq
}

func (f *fixture) storeAgent(nodeID, token string) *storeAgent {
	f.t.Helper()
	sa := &storeAgent{f: f, token: token, stored: map[string][]byte{}, puts: map[string]chan struct{}{}}
	f.agentWith(nodeID, token, protocol.Hello{TotalMB: 1004}, sa.handle)
	return sa
}

func (sa *storeAgent) put(id string) chan struct{} {
	sa.mu.Lock()
	defer sa.mu.Unlock()
	ch, ok := sa.puts[id]
	if !ok {
		ch = make(chan struct{})
		sa.puts[id] = ch
	}
	return ch
}

func (sa *storeAgent) handle(env protocol.Envelope) (any, error) {
	switch env.Type {
	case protocol.TypeTunnelOpen:
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		var args protocol.StoreArgs
		_ = json.Unmarshal(req.Args, &args)
		go sa.serve(req, args.BackupID)
	case protocol.TypeBackupConfirm:
		var req protocol.BackupConfirmReq
		_ = env.Decode(&req)
		select {
		case <-sa.put(req.BackupID):
		case <-time.After(5 * time.Second):
			return nil, errors.New("A cópia do backup não chegou à máquina de destino.")
		}
		sa.mu.Lock()
		defer sa.mu.Unlock()
		if int64(len(sa.stored[req.BackupID])) != req.Size {
			return nil, errors.New("tamanho diferente")
		}
	case protocol.TypeRestoreConfirm:
		var req protocol.RestoreConfirmReq
		_ = env.Decode(&req)
		select {
		case <-sa.put("restore:" + req.TunnelID):
		case <-time.After(5 * time.Second):
			return nil, errors.New("A restauração não chegou a esta máquina.")
		}
	case protocol.TypeBackupDelete:
		var req protocol.BackupDeleteReq
		_ = env.Decode(&req)
		sa.mu.Lock()
		sa.deletes = append(sa.deletes, req)
		sa.mu.Unlock()
	}
	return struct{}{}, nil
}

func (sa *storeAgent) serve(req protocol.TunnelOpenReq, backupID string) {
	c, _, err := hubtest.DialTunnel(sa.f.srv.URL, req.TunnelID, sa.token)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch req.Kind {
	case protocol.TunnelArchive:
		_, _ = tunnel.NewWriter(ctx, c).Write(sa.archive)
		_ = tunnel.CloseOK(c)
	case protocol.TunnelStorePut:
		data, err := io.ReadAll(tunnel.NewReader(ctx, c))
		if err == nil {
			sa.mu.Lock()
			sa.stored[backupID] = data
			sa.mu.Unlock()
		}
		close(sa.put(backupID))
	case protocol.TunnelRestore:
		data, err := io.ReadAll(tunnel.NewReader(ctx, c))
		if err == nil {
			sa.mu.Lock()
			sa.stored["restore:"+req.TunnelID] = data
			sa.mu.Unlock()
		}
		close(sa.put("restore:" + req.TunnelID))
	case protocol.TunnelStoreGet:
		sa.mu.Lock()
		data, ok := sa.stored[backupID]
		sa.mu.Unlock()
		if !ok {
			_ = tunnel.CloseErr(c, "Backup não encontrado nesta máquina.")
			return
		}
		_, _ = tunnel.NewWriter(ctx, c).Write(data)
		_ = tunnel.CloseOK(c)
	}
}

func (sa *storeAgent) deleteReqs() []protocol.BackupDeleteReq {
	sa.mu.Lock()
	defer sa.mu.Unlock()
	return append([]protocol.BackupDeleteReq(nil), sa.deletes...)
}

type backupList struct {
	Backups []struct {
		ID          string `json:"id"`
		Kind        string `json:"kind"`
		Status      string `json:"status"`
		Size        int64  `json:"size"`
		CreatedAt   int64  `json:"createdAt"`
		NodeID      string `json:"nodeId"`
		NodeName    string `json:"nodeName"`
		Available   bool   `json:"available"`
		SameAccount bool   `json:"sameAccount"`
		Error       string `json:"error"`
	} `json:"backups"`
	Warning *string `json:"warning"`
}

func (f *fixture) listBackups(botID string) backupList {
	f.t.Helper()
	r := f.do("GET", "/api/bots/"+botID+"/backups", nil, nil)
	if r.code != 200 {
		f.t.Fatalf("list: %d %s", r.code, r.body)
	}
	var out backupList
	r.json(f.t, &out)
	if out.Warning == nil {
		f.t.Fatalf("warning missing: %s", r.body)
	}
	return out
}

func TestPatchNodeAccount(t *testing.T) {
	f := setup(t, 1<<20)
	f.login()
	path := "/api/nodes/" + f.node.ID
	body := func(acc any) map[string]any {
		m := map[string]any{"name": "vps1", "description": "", "icon": "bi-hdd", "color": "#000000"}
		if acc != nil {
			m["account"] = acc
		}
		return m
	}
	r := f.doJSON("PATCH", path, body("  Oracle Conta 1 "))
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var v struct {
		Account string `json:"account"`
	}
	r.json(t, &v)
	if v.Account != "Oracle Conta 1" {
		t.Fatalf("%s", r.body)
	}
	var list []struct {
		Account string `json:"account"`
	}
	f.do("GET", "/api/nodes", nil, nil).json(t, &list)
	if len(list) != 1 || list[0].Account != "Oracle Conta 1" {
		t.Fatalf("%+v", list)
	}
	if n, _ := f.st.ListNodes(); n[0].Account != "Oracle Conta 1" {
		t.Fatalf("stored %+v", n[0])
	}
	for _, bad := range []any{nil, strings.Repeat("ç", 41), "a\tb", 12} {
		r := f.doJSON("PATCH", path, body(bad))
		if bad == 12 {
			if r.code != http.StatusBadRequest {
				t.Fatalf("number: %d", r.code)
			}
			continue
		}
		if r.code != http.StatusBadRequest || r.errMsg(t) != "Conta inválida (até 40 caracteres)." {
			t.Fatalf("%q: %d %s", bad, r.code, r.body)
		}
	}
	if r := f.doJSON("PATCH", path, body(strings.Repeat("ç", 40))); r.code != 200 {
		t.Fatalf("40 runes: %d %s", r.code, r.body)
	}
	if r := f.doJSON("PATCH", path, body("")); r.code != 200 {
		t.Fatalf("clear: %d %s", r.code, r.body)
	}
	if n, _ := f.st.ListNodes(); n[0].Account != "" {
		t.Fatalf("not cleared: %+v", n[0])
	}
}

func TestBotDeleteCascadesBackups(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	f.addBot("efgh5678", f.node.ID)
	okAgent(f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004}))
	holder, htok := f.extraNode("guarda", "c2")
	gone, _ := f.extraNode("sumida", "c3")
	sa := f.storeAgent(holder.ID, htok)
	now := time.Now()
	f.okBackup("00000000000000a1", "abcd1234", holder.ID, store.BackupAuto, 10, now)
	f.okBackup("00000000000000a2", "abcd1234", gone.ID, store.BackupAuto, 10, now)
	f.okBackup("00000000000000b1", "efgh5678", holder.ID, store.BackupAuto, 10, now)
	f.login()

	if r := f.do("DELETE", "/api/bots/abcd1234", nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	dels := sa.deleteReqs()
	if len(dels) != 1 || dels[0].BotID != "abcd1234" || !dels[0].All {
		t.Fatalf("%+v", dels)
	}
	if _, err := f.st.GetBackup("00000000000000a1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("record on the online holder kept")
	}
	if b, _ := f.st.GetBackup("00000000000000a2"); b.Status != store.BackupDeleting {
		t.Fatalf("offline holder: %+v", b)
	}
	if b, _ := f.st.GetBackup("00000000000000b1"); b.Status != store.BackupOK {
		t.Fatalf("other bot's backup touched: %+v", b)
	}

	// Deleting a bot while a job runs on it is refused.
	unlock, _ := f.jobs().TryLock("efgh5678", "backup")
	r := f.do("DELETE", "/api/bots/efgh5678", nil, nil)
	unlock()
	if r.code != http.StatusConflict || r.errMsg(t) != "Já existe uma operação em andamento neste bot." {
		t.Fatalf("busy: %d %s", r.code, r.body)
	}
}

func TestBackupEndpoints(t *testing.T) {
	f := setup(t, 1<<20)
	f.setAccount(f.node, "c1")
	f.addBot("abcd1234", f.node.ID)
	f.login()
	// Machine offline: clear error, nothing recorded.
	r := f.doJSON("POST", "/api/bots/abcd1234/backups", nil)
	if r.code != http.StatusServiceUnavailable || r.errMsg(t) != "A máquina está offline; tente novamente quando ela voltar." {
		t.Fatalf("offline: %d %s", r.code, r.body)
	}
	if l := f.listBackups("abcd1234"); len(l.Backups) != 0 || *l.Warning != "" {
		t.Fatalf("%+v", l)
	}
	src := f.storeAgent(f.node.ID, f.token)
	src.archive = bytes.Repeat([]byte("dados do bot "), 5000)
	// No other machine yet.
	r = f.doJSON("POST", "/api/bots/abcd1234/backups", nil)
	if r.code != http.StatusServiceUnavailable || r.errMsg(t) != "Nenhuma outra máquina online para guardar o backup." {
		t.Fatalf("no target: %d %s", r.code, r.body)
	}
	holder, htok := f.extraNode("guarda", "c2")
	hold := f.storeAgent(holder.ID, htok)

	r = f.doJSON("POST", "/api/bots/abcd1234/backups", nil)
	if r.code != http.StatusAccepted {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var started struct {
		Backup struct {
			ID, Status, NodeID, Kind string
		} `json:"backup"`
	}
	r.json(t, &started)
	if started.Backup.Status != "running" || started.Backup.NodeID != holder.ID || started.Backup.Kind != "manual" {
		t.Fatalf("%s", r.body)
	}
	id := started.Backup.ID
	waitFor(t, func() bool { b, _ := f.st.GetBackup(id); return b.Status == store.BackupOK })
	waitFor(t, func() bool { return !f.jobs().Busy("abcd1234") })

	l := f.listBackups("abcd1234")
	if len(l.Backups) != 1 || *l.Warning != "" {
		t.Fatalf("%+v", l)
	}
	b := l.Backups[0]
	if b.ID != id || b.Kind != "manual" || b.Status != "ok" || b.Size != int64(len(src.archive)) || b.NodeID != holder.ID ||
		b.NodeName != "guarda" || !b.Available || b.SameAccount || b.Error != "" || b.CreatedAt == 0 {
		t.Fatalf("%+v", b)
	}

	// Download.
	r = f.do("GET", "/api/bots/abcd1234/backups/"+id+"/download", nil, nil)
	if r.code != 200 || !bytes.Equal(r.body, src.archive) {
		t.Fatalf("download: %d (%d bytes) %s", r.code, len(r.body), r.body[:min(len(r.body), 200)])
	}
	cd := r.hdr.Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="bot-abcd1234-`) || !strings.HasSuffix(cd, `.zip"`) ||
		r.hdr.Get("Content-Type") != "application/zip" || r.hdr.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Fatalf("headers: %v", r.hdr)
	}
	want := time.Unix(b.CreatedAt, 0).Format("2006-01-02-1504")
	if !strings.Contains(cd, want) {
		t.Fatalf("%s lacks %s", cd, want)
	}
	if r := f.do("GET", "/api/bots/abcd1234/backups/0123456789abcdef/download", nil, nil); r.code != http.StatusNotFound || r.errMsg(t) != "Backup não encontrado." {
		t.Fatalf("unknown: %d %s", r.code, r.body)
	}
	if r := f.do("GET", "/api/bots/abcd1234/backups/..%2f..%2fx/download", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("bad id: %d", r.code)
	}
	// The holder lost the file: the error comes back as JSON, not as a broken zip.
	hold.mu.Lock()
	delete(hold.stored, id)
	hold.mu.Unlock()
	r = f.do("GET", "/api/bots/abcd1234/backups/"+id+"/download", nil, nil)
	if r.code != http.StatusBadRequest || r.errMsg(t) != "Backup não encontrado nesta máquina." || r.hdr.Get("Content-Disposition") != "" {
		t.Fatalf("missing on holder: %d %s %v", r.code, r.body, r.hdr)
	}

	// Busy bot.
	unlock, _ := f.jobs().TryLock("abcd1234", "deploy")
	r = f.doJSON("POST", "/api/bots/abcd1234/backups", nil)
	if r.code != http.StatusConflict || r.errMsg(t) != "Já existe uma operação em andamento neste bot." {
		t.Fatalf("busy: %d %s", r.code, r.body)
	}
	if r := f.do("DELETE", "/api/bots/abcd1234/backups/"+id, nil, nil); r.code != http.StatusConflict {
		t.Fatalf("delete busy: %d %s", r.code, r.body)
	}
	unlock()

	// Delete.
	r = f.do("DELETE", "/api/bots/abcd1234/backups/"+id, nil, nil)
	var del struct {
		OK      bool `json:"ok"`
		Pending bool `json:"pending"`
	}
	r.json(t, &del)
	if r.code != 200 || !del.OK || del.Pending {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if dels := hold.deleteReqs(); len(dels) != 1 || len(dels[0].BackupIDs) != 1 || dels[0].BackupIDs[0] != id {
		t.Fatalf("%+v", dels)
	}
	if l := f.listBackups("abcd1234"); len(l.Backups) != 0 {
		t.Fatalf("%+v", l)
	}
	if r := f.do("DELETE", "/api/bots/abcd1234/backups/"+id, nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("delete twice: %d", r.code)
	}
	if r := f.do("GET", "/api/bots/zzzz9999/backups", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("unknown bot: %d", r.code)
	}
}

func TestBackupWarnings(t *testing.T) {
	f := setup(t, 1<<20)
	f.setAccount(f.node, "c1")
	f.addBot("abcd1234", f.node.ID)
	same, stok := f.extraNode("vizinha", "C1")
	other, otok := f.extraNode("longe", "c2")
	f.login()
	now := time.Now()
	f.okBackup("00000000000000a1", "abcd1234", same.ID, store.BackupAuto, 10, now.Add(-time.Hour))
	okAgent(f.agent(same.ID, stok, protocol.Hello{TotalMB: 1004}))

	l := f.listBackups("abcd1234")
	if *l.Warning != "Nenhuma cópia segura em outra conta" || !l.Backups[0].SameAccount || !l.Backups[0].Available {
		t.Fatalf("%+v", l)
	}
	// A newer copy in another account, but its machine is offline.
	f.okBackup("00000000000000a2", "abcd1234", other.ID, store.BackupAuto, 10, now)
	l = f.listBackups("abcd1234")
	if *l.Warning != "A máquina que guarda as cópias está offline" || l.Backups[0].Available || l.Backups[0].SameAccount {
		t.Fatalf("%+v", l)
	}
	okAgent(f.agent(other.ID, otok, protocol.Hello{TotalMB: 1004}))
	if l := f.listBackups("abcd1234"); *l.Warning != "" {
		t.Fatalf("%+v", l)
	}
}

// restored returns what the agent's restore tunnels received.
func (sa *storeAgent) restored() [][]byte {
	sa.mu.Lock()
	defer sa.mu.Unlock()
	var out [][]byte
	for k, v := range sa.stored {
		if strings.HasPrefix(k, "restore:") {
			out = append(out, v)
		}
	}
	return out
}

func TestRestoreAndMoveEndpoints(t *testing.T) {
	f := setup(t, 1<<20)
	f.setAccount(f.node, "c1")
	f.addBot("abcd1234", f.node.ID)
	holder, htok := f.extraNode("guarda", "c2")
	dest, dtok := f.extraNode("destino", "c3")
	const bid = "00000000000000c1"
	f.okBackup(bid, "abcd1234", holder.ID, store.BackupAuto, 4, time.Now())
	f.login()
	restore := func(body any) resp { return f.doJSON("POST", "/api/bots/abcd1234/restore", body) }
	move := func(body any) resp { return f.doJSON("POST", "/api/bots/abcd1234/move", body) }
	expect := func(r resp, code int, msg string) {
		t.Helper()
		if r.code != code || r.errMsg(t) != msg {
			t.Fatalf("want %d %q, got %d %s", code, msg, r.code, r.body)
		}
	}

	expect(restore(map[string]string{"backupId": bid}), http.StatusServiceUnavailable, "A máquina que guarda este backup está offline.")
	sh := f.storeAgent(holder.ID, htok)
	sh.mu.Lock()
	sh.stored[bid] = []byte("zip!")
	sh.mu.Unlock()
	expect(restore(map[string]string{"backupId": bid}), http.StatusServiceUnavailable,
		"A máquina do bot está offline. Escolha outra máquina para restaurar o backup nela.")
	expect(move(map[string]string{"nodeId": dest.ID}), http.StatusServiceUnavailable,
		"A máquina atual do bot está offline. Use Restaurar em outra máquina a partir de um backup.")
	expect(restore(map[string]string{"backupId": "00000000000000ff"}), http.StatusNotFound, "Backup não encontrado.")
	expect(restore(map[string]string{"backupId": bid, "nodeId": "../x"}), http.StatusBadRequest, "Máquina não encontrada.")
	expect(restore(map[string]string{"backupId": bid, "nodeId": "zzzz0000"}), http.StatusBadRequest, "Máquina não encontrada.")
	expect(restore(map[string]string{"backupId": bid, "nodeId": dest.ID}), http.StatusServiceUnavailable, "A máquina escolhida está offline.")
	expect(move(map[string]string{}), http.StatusBadRequest, "Escolha a máquina de destino.")
	expect(restore(map[string]string{"nodeId": dest.ID}), http.StatusBadRequest, "Escolha o backup a restaurar.")
	if r := f.do("POST", "/api/bots/abcd1234/restore", strings.NewReader(`{"backupId":`), nil); r.code != http.StatusBadRequest {
		t.Fatalf("bad json: %d %s", r.code, r.body)
	}
	if r := f.do("POST", "/api/bots/nonexist/move", strings.NewReader(`{"nodeId":"`+dest.ID+`"}`), nil); r.code != http.StatusNotFound {
		t.Fatalf("missing bot: %d", r.code)
	}

	// Recover on another machine while the bot's machine is down.
	sd := f.storeAgent(dest.ID, dtok)
	r := restore(map[string]string{"backupId": bid, "nodeId": dest.ID})
	if r.code != http.StatusAccepted {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var started struct {
		OK  bool   `json:"ok"`
		Job string `json:"job"`
	}
	r.json(t, &started)
	if !started.OK || started.Job != "restore" {
		t.Fatalf("%s", r.body)
	}
	waitFor(t, func() bool { b, _ := f.st.GetBot("abcd1234"); return b.NodeID == dest.ID && !f.jobs().Busy("abcd1234") })
	if got := sd.restored(); len(got) != 1 || string(got[0]) != "zip!" {
		t.Fatalf("restored %q", got)
	}
	// The backup has no kept version: the bot says its code came from the backup.
	var view struct {
		CodeRestoredAt int64 `json:"codeRestoredAt"`
	}
	f.do("GET", "/api/bots/abcd1234", nil, nil).json(t, &view)
	if bk, _ := f.st.GetBackup(bid); view.CodeRestoredAt != bk.CreatedAt.Unix() {
		t.Fatalf("codeRestoredAt %d", view.CodeRestoredAt)
	}

	// Move it back once its old machine is online again.
	expect(move(map[string]string{"nodeId": f.node.ID}), http.StatusServiceUnavailable, "A máquina escolhida está offline.")
	f.storeAgent(f.node.ID, f.token)
	// It reconnects with its old copy, which the hub deletes (its tombstone goes with it).
	waitFor(t, func() bool {
		ids, _ := f.st.ListTombstones(f.node.ID)
		return len(ids) == 0 && !f.jobs().Busy("abcd1234")
	})
	sd.archive = []byte("arquivos do bot")
	expect(move(map[string]string{"nodeId": dest.ID}), http.StatusBadRequest, "O bot já está nesta máquina.")
	if r := move(map[string]string{"nodeId": f.node.ID}); r.code != http.StatusAccepted {
		t.Fatalf("%d %s", r.code, r.body)
	}
	waitFor(t, func() bool {
		b, _ := f.st.GetBot("abcd1234")
		return b.NodeID == f.node.ID && !f.jobs().Busy("abcd1234")
	})

	// Not enough RAM on the chosen machine (same rule as creating a bot).
	if err := f.st.CreateBot(store.Bot{ID: "big00001", Name: "grande", NodeID: holder.ID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 800}); err != nil {
		t.Fatal(err)
	}
	expect(move(map[string]string{"nodeId": holder.ID}), http.StatusConflict, "A máquina escolhida não tem RAM livre suficiente para este bot.")
	var nodes []struct {
		ID     string `json:"id"`
		FreeMB int    `json:"freeMb"`
	}
	f.do("GET", "/api/nodes", nil, nil).json(t, &nodes)
	for _, n := range nodes {
		if n.ID == holder.ID && n.FreeMB != 1004-800-150 {
			t.Fatalf("free RAM %+v", n)
		}
	}

	// One job at a time; while a restore or move runs, commands for the bot wait.
	unlock, _ := f.jobs().TryLock("abcd1234", "move")
	expect(restore(map[string]string{"backupId": bid}), http.StatusConflict, "Já existe uma operação em andamento neste bot.")
	expect(move(map[string]string{"nodeId": dest.ID}), http.StatusConflict, "Já existe uma operação em andamento neste bot.")
	expect(f.do("POST", "/api/bots/abcd1234/start", nil, nil), http.StatusConflict, "Já existe uma operação em andamento neste bot.")
	expect(f.doJSON("PUT", "/api/bots/abcd1234/env", map[string]string{"A": "b"}), http.StatusConflict, "Já existe uma operação em andamento neste bot.")
	expect(f.doJSON("PATCH", "/api/bots/abcd1234", map[string]any{"name": "x"}), http.StatusConflict, "Já existe uma operação em andamento neste bot.")
	unlock()
	if r := f.do("POST", "/api/bots/abcd1234/start", nil, nil); r.code != 200 {
		t.Fatalf("start after the job: %d %s", r.code, r.body)
	}
	// Beside other jobs (a backup) the quick commands still run.
	unlock, _ = f.jobs().TryLock("abcd1234", "backup")
	if r := f.do("POST", "/api/bots/abcd1234/stop", nil, nil); r.code != 200 {
		t.Fatalf("stop during a backup: %d %s", r.code, r.body)
	}
	unlock()
	// While a quick command is in flight, a restore or move cannot start.
	done, _ := f.jobs().TryQuick("abcd1234")
	expect(move(map[string]string{"nodeId": dest.ID}), http.StatusConflict, "Já existe uma operação em andamento neste bot.")
	done()
}
