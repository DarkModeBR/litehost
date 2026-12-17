package api_test

import (
	"net/http"
	"testing"
	"time"

	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/protocol"
)

// A dead machine (f.node, offline) with two bots: abcd1234 has a backup kept on another
// machine (holder, online), efgh5678 has none.
func (f *fixture) deadNodeWithBackup() (holderID string, sa *storeAgent) {
	f.t.Helper()
	f.addBot("abcd1234", f.node.ID)
	f.addBot("efgh5678", f.node.ID)
	holder, tok := f.extraNode("guarda", "c2")
	f.okBackup("00000000000000a1", "abcd1234", holder.ID, "auto", 3, time.Now().Add(-time.Hour))
	f.okBackup("00000000000000b1", "efgh5678", f.node.ID, "auto", 3, time.Now().Add(-time.Hour)) // held on the dead one
	sa = f.storeAgent(holder.ID, tok)
	sa.mu.Lock()
	sa.stored["00000000000000a1"] = makeZip(f.t, map[string]string{"index.js": "oi"})
	sa.mu.Unlock()
	f.login()
	return holder.ID, sa
}

// Removing a machine takes every one of its bots' job lock: while a restore of one of them
// runs, the removal is refused and nothing changes.
func TestDeleteNodeRefusedWhileBotJobRuns(t *testing.T) {
	f := setup(t, 1<<20)
	f.deadNodeWithBackup()
	unlock, ok := f.jobs().TryLock("efgh5678", "restore")
	if !ok {
		t.Fatal("lock")
	}
	r := f.do("DELETE", "/api/nodes/"+f.node.ID+"?withBots=1", nil, nil)
	if r.code != http.StatusConflict || r.errMsg(t) != "Já existe uma operação em andamento neste bot." {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 2 {
		t.Fatalf("bots %+v", bots)
	}
	if nodes, _ := f.st.ListNodes(); len(nodes) != 2 {
		t.Fatalf("nodes %+v", nodes)
	}
	if f.jobs().Busy("abcd1234") {
		t.Fatal("lock of the other bot kept")
	}
	unlock()
	if r := f.do("DELETE", "/api/nodes/"+f.node.ID+"?withBots=1", nil, nil); r.code != 200 {
		t.Fatalf("after the job: %d %s", r.code, r.body)
	}
	if f.jobs().Busy("abcd1234") || f.jobs().Busy("efgh5678") {
		t.Fatal("locks kept")
	}
}

// By default the bots' backups on other machines survive the machine's removal: the bot that
// has one stays (no machine, restorable elsewhere), the one without is removed, and the
// holder is never asked to delete anything. A restore elsewhere then brings the bot back.
func TestDeleteNodeKeepsOtherMachinesBackups(t *testing.T) {
	f := setup(t, 1<<20)
	holderID, sa := f.deadNodeWithBackup()
	var nodes []struct {
		ID           string `json:"id"`
		BackedUpBots int    `json:"backedUpBots"`
	}
	f.do("GET", "/api/nodes", nil, nil).json(t, &nodes)
	for _, n := range nodes {
		if n.ID == f.node.ID && n.BackedUpBots != 1 {
			t.Fatalf("backedUpBots %+v", nodes)
		}
	}

	if r := f.do("DELETE", "/api/nodes/"+f.node.ID+"?withBots=1", nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if d := sa.deleteReqs(); len(d) != 0 {
		t.Fatalf("holder asked to delete %+v", d)
	}
	if r := f.do("GET", "/api/bots/efgh5678", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("bot without backup kept: %d", r.code)
	}
	var bot struct {
		NodeID      string `json:"nodeId"`
		NodeRemoved bool   `json:"nodeRemoved"`
	}
	r := f.do("GET", "/api/bots/abcd1234", nil, nil)
	r.json(t, &bot)
	if r.code != 200 || !bot.NodeRemoved || bot.NodeID != f.node.ID {
		t.Fatalf("kept bot: %d %s", r.code, r.body)
	}
	list := f.listBackups("abcd1234")
	if len(list.Backups) != 1 || list.Backups[0].ID != "00000000000000a1" || !list.Backups[0].Available {
		t.Fatalf("backups %+v", list.Backups)
	}
	f.do("GET", "/api/nodes", nil, nil).json(t, &nodes)
	if len(nodes) != 1 || nodes[0].ID != holderID {
		t.Fatalf("nodes listed %+v", nodes)
	}
	if b, err := f.st.GetBackup("00000000000000b1"); err == nil {
		t.Fatalf("record of the copy held on the removed machine kept: %+v", b)
	}
	// The machine's token is revoked.
	if _, resp, err := hubtest.Dial(f.srv.URL+"/api/agent/ws", f.token); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token accepted: %v", err)
	}

	// Restaurar em outra máquina works and the removed machine is then forgotten for good.
	if r := f.doJSON("POST", "/api/bots/abcd1234/restore", map[string]string{"backupId": "00000000000000a1", "nodeId": holderID}); r.code != http.StatusAccepted {
		t.Fatalf("restore: %d %s", r.code, r.body)
	}
	waitFor(t, func() bool { b, err := f.st.GetBot("abcd1234"); return err == nil && b.NodeID == holderID })
	waitFor(t, func() bool { return !f.jobs().Busy("abcd1234") })
	if ts, _ := f.st.ListTombstones(f.node.ID); len(ts) != 0 {
		t.Fatalf("tombstones on the removed machine: %v", ts)
	}
	if err := f.st.UpdateNodeInfo(f.node.ID, protocol.Hello{}, time.Now()); err == nil {
		t.Fatal("removed machine row kept after its last bot left")
	}
}

// With dropBackups=1 every bot of the machine goes, with all its backups on other machines.
func TestDeleteNodeDropsBackupsWhenAsked(t *testing.T) {
	f := setup(t, 1<<20)
	_, sa := f.deadNodeWithBackup()
	if r := f.do("DELETE", "/api/nodes/"+f.node.ID+"?withBots=1&dropBackups=1", nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 0 {
		t.Fatalf("bots kept %+v", bots)
	}
	if list, _ := f.st.ListBackups("abcd1234"); len(list) != 0 {
		t.Fatalf("backups kept %+v", list)
	}
	d := sa.deleteReqs()
	if len(d) != 1 || d[0].BotID != "abcd1234" || !d[0].All {
		t.Fatalf("holder deletes %+v", d)
	}
	if nodes, _ := f.st.ListNodes(); len(nodes) != 1 {
		t.Fatalf("nodes %+v", nodes)
	}
}

// GET /api/bots/{id} names the job holding the bot, so a page that missed the bot.job events
// (reconnect, panel restart) shows it, and stops showing it once it ended.
func TestGetBotReportsRunningJob(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	f.login()
	var bot struct {
		Job string `json:"job"`
	}
	f.do("GET", "/api/bots/abcd1234", nil, nil).json(t, &bot)
	if bot.Job != "" {
		t.Fatalf("job %q", bot.Job)
	}
	unlock, _ := f.jobs().TryLock("abcd1234", "move")
	f.do("GET", "/api/bots/abcd1234", nil, nil).json(t, &bot)
	if bot.Job != "move" {
		t.Fatalf("job %q", bot.Job)
	}
	unlock()
	bot.Job = ""
	f.do("GET", "/api/bots/abcd1234", nil, nil).json(t, &bot)
	if bot.Job != "" {
		t.Fatalf("job after unlock %q", bot.Job)
	}
}
