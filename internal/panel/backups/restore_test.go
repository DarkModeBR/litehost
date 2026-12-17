package backups

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

const (
	srcBackup = "00000000000000b1"
	verOld    = "00000000000000a1"
	verNew    = "00000000000000a2"
)

// okBackupOf records a successful backup of the bot made at version vid and held by nodeID.
func (e *env) okBackupOf(id, botID, nodeID, kind, vid string, size int64) {
	e.t.Helper()
	if err := e.st.CreateBackup(store.Backup{ID: id, BotID: botID, NodeID: nodeID, Kind: kind, VersionID: vid,
		CreatedAt: time.Now().Add(-time.Hour)}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.FinishBackup(id, size, ""); err != nil {
		e.t.Fatal(err)
	}
}

// failArchive makes an archive handler that fails with reason.
func failArchive(reason string) func(c *websocket.Conn) {
	return func(c *websocket.Conn) { _ = tunnel.CloseErr(c, reason) }
}

func (e *env) tombstones(nodeID string) []string {
	e.t.Helper()
	ids, err := e.st.ListTombstones(nodeID)
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func (e *env) versions(botID string, ids ...string) {
	e.t.Helper()
	for _, id := range ids {
		if _, err := e.st.AddVersion(store.Version{ID: id, BotID: botID, Size: 1, FileCount: 1}); err != nil {
			e.t.Fatal(err)
		}
	}
}

// jobEvents returns the bot.job events of job, in order.
func (ev *events) of(job string) []hub.Event {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	var out []hub.Event
	for _, x := range ev.evs {
		if x.Type == "bot.job" && x.Job == job {
			out = append(out, x)
		}
	}
	return out
}

func lastPhase(evs []hub.Event) (string, string) {
	if len(evs) == 0 {
		return "", ""
	}
	return evs[len(evs)-1].Phase, evs[len(evs)-1].Message
}

func TestRestoreSameNodeTakesSafetyBackupFirst(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	if err := e.st.SetEnv(b.ID, map[string]string{"TOKEN": "x"}); err != nil {
		t.Fatal(err)
	}
	e.versions(b.ID, verOld, verNew)
	zip := randBytes(t, 256<<10)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupManual, verOld, int64(len(zip)))
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado atual"))
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, zip)
	ev := e.captureEvents()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.svc.Restore(ctx, b.ID, srcBackup, ""); err != nil {
		t.Fatal(err)
	}

	// The safety backup (archive of the current state) came before the restore tunnel.
	if got := fs.tunnels(); len(got) != 2 || got[0] != protocol.TunnelArchive || got[1] != protocol.TunnelRestore {
		t.Fatalf("tunnels on the bot's machine: %v", got)
	}
	list, _ := e.st.ListBackups(b.ID)
	var safety []store.Backup
	for _, x := range list {
		if x.Kind == store.BackupSafety {
			safety = append(safety, x)
		}
	}
	if len(safety) != 1 || safety[0].Status != store.BackupOK || safety[0].NodeID != hold.node.ID {
		t.Fatalf("safety backup: %+v", safety)
	}
	if _, _, stored := fh.snapshot(); string(stored[safety[0].ID]) != "estado atual" || !bytes.Equal(stored[srcBackup], zip) {
		t.Fatal("holder copies wrong")
	}
	// The backup's bytes reached the bot's machine, restoring in place with the panel's env.
	data, args, confirms := fs.restores()
	if len(data) != 1 || len(confirms) != 1 {
		t.Fatalf("restores %d confirms %d", len(data), len(confirms))
	}
	tid := confirms[0].TunnelID
	if confirms[0].BotID != b.ID || !bytes.Equal(data[tid], zip) {
		t.Fatalf("confirm %+v, %d bytes", confirms[0], len(data[tid]))
	}
	a := args[tid]
	if a.Create || a.Spec == nil || a.Spec.ID != b.ID || a.Spec.MemoryMB != b.MemoryMB || a.Env["TOKEN"] != "x" {
		t.Fatalf("args %+v", a)
	}
	// Nothing stopped, started or deleted from the panel: the agent's restore does that itself.
	if cmds := fs.commands(); len(cmds) != 0 {
		t.Fatalf("commands %v", cmds)
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != src.node.ID {
		t.Fatalf("node changed: %+v", got)
	}
	if v, err := e.st.CurrentVersion(b.ID); err != nil || v.ID != verOld {
		t.Fatalf("current version %v %+v", err, v)
	}
	if e.svc.Jobs.Busy(b.ID) || e.svc.isProtected(srcBackup) {
		t.Fatal("lock or protection leaked")
	}
	if phase, _ := lastPhase(ev.of("restore")); phase != "done" {
		t.Fatalf("restore events: %+v", ev.of("restore"))
	}
	if len(ev.of("backup")) != 0 {
		t.Fatalf("the safety backup reported as its own job: %+v", ev.of("backup"))
	}
	var sawSafety bool
	for _, x := range ev.of("restore") {
		sawSafety = sawSafety || strings.HasPrefix(x.Message, "Backup de segurança: ")
	}
	if !sawSafety {
		t.Fatal("no safety backup progress under the restore job")
	}
}

func TestRestoreElsewhereWhenNodeOffline(t *testing.T) {
	e := newEnv(t)
	e.h.SetJobs(e.svc.Jobs)
	dead, hold, tgt := e.machine("morta", "c1"), e.machine("guarda", "c2"), e.machine("nova", "c3")
	b := e.bot("abcd1234", dead.node.ID)
	if err := e.st.SetEnv(b.ID, map[string]string{"TOKEN": "x"}); err != nil {
		t.Fatal(err)
	}
	e.versions(b.ID, verOld, verNew)
	zip := randBytes(t, 128<<10)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupAuto, verOld, int64(len(zip)))
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, zip)
	ft := e.agent(tgt, 50)
	ev := e.captureEvents()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.svc.Restore(ctx, b.ID, srcBackup, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.st.GetBot(b.ID)
	if got.NodeID != tgt.node.ID || got.Status != protocol.StatusInstalling {
		t.Fatalf("bot %+v", got)
	}
	data, args, confirms := ft.restores()
	if len(confirms) != 1 || !bytes.Equal(data[confirms[0].TunnelID], zip) {
		t.Fatalf("restore on the new machine: %d confirms", len(confirms))
	}
	a := args[confirms[0].TunnelID]
	if !a.Create || a.Spec == nil || *a.Spec != (protocol.BotSpec{ID: b.ID, Name: b.Name, Language: b.Language, Entry: b.Entry, MemoryMB: b.MemoryMB, Enabled: true}) || a.Env["TOKEN"] != "x" {
		t.Fatalf("args %+v", a)
	}
	if cmds := ft.commands(); len(cmds) != 0 {
		t.Fatalf("commands on the new machine: %v", cmds)
	}
	list, _ := e.st.ListBackups(b.ID)
	if len(list) != 1 { // no safety backup: the bot's machine is offline
		t.Fatalf("backups %+v", list)
	}
	if v, _ := e.st.CurrentVersion(b.ID); v.ID != verOld {
		t.Fatalf("current version %+v", v)
	}
	if e.svc.Jobs.Busy(b.ID) || e.svc.isProtected(srcBackup) {
		t.Fatal("lock or protection leaked")
	}
	if phase, _ := lastPhase(ev.of("restore")); phase != "done" {
		t.Fatalf("events %+v", ev.of("restore"))
	}

	// The old copy is tombstoned; the new machine's is not.
	if ids := e.tombstones(dead.node.ID); len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("tombstones of the dead machine: %v", ids)
	}
	if ids := e.tombstones(tgt.node.ID); len(ids) != 0 {
		t.Fatalf("tombstones of the new machine: %v", ids)
	}
	// The dead machine comes back with the old copy: the panel removes it there.
	fd := e.agent(dead, 50, protocol.BotState{ID: b.ID, Status: protocol.StatusRunning})
	waitFor(t, "old copy removed", func() bool { return len(fd.commands()) == 1 })
	if cmds := fd.commands(); cmds[0] != protocol.TypeDelete+":"+b.ID {
		t.Fatalf("commands on the old machine: %v", cmds)
	}
	waitFor(t, "tombstone cleared", func() bool { return len(e.tombstones(dead.node.ID)) == 0 })
	if got, _ := e.st.GetBot(b.ID); got.NodeID != tgt.node.ID {
		t.Fatalf("bot %+v", got)
	}
}

func TestRestoreElsewhereRemovesOldCopyWhenOnline(t *testing.T) {
	e := newEnv(t)
	src, hold, tgt := e.machine("origem", "c1"), e.machine("guarda", "c2"), e.machine("nova", "c3")
	b := e.bot("abcd1234", src.node.ID)
	zip := randBytes(t, 64<<10)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupAuto, "", int64(len(zip)))
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado atual"))
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, zip)
	ft := e.agent(tgt, 50)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.svc.Restore(ctx, b.ID, srcBackup, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != tgt.node.ID {
		t.Fatalf("bot %+v", got)
	}
	// Safety backup of the current state first, then stopped (two copies never run at once),
	// then removed once the new machine took over.
	if got := fs.tunnels(); len(got) != 1 || got[0] != protocol.TunnelArchive {
		t.Fatalf("tunnels on the old machine: %v", got)
	}
	if cmds := fs.commands(); strings.Join(cmds, ",") != "bot.stop:abcd1234,bot.delete:abcd1234" {
		t.Fatalf("commands on the old machine: %v", cmds)
	}
	if _, _, confirms := ft.restores(); len(confirms) != 1 {
		t.Fatal("no restore on the new machine")
	}
	for _, n := range []string{src.node.ID, tgt.node.ID} {
		if ids := e.tombstones(n); len(ids) != 0 {
			t.Fatalf("tombstones left on %s: %v", n, ids)
		}
	}
	// The backup's code matches no kept version: none is current, the bot is marked.
	if at, ok, _ := e.st.CodeRestoredAt(b.ID); !ok || at.IsZero() {
		t.Fatal("code not marked as restored from the backup")
	}
}

func TestRestoreElsewhereKeepsTombstoneWhenOldCopyStays(t *testing.T) {
	e := newEnv(t)
	src, hold, tgt := e.machine("origem", "c1"), e.machine("guarda", "c2"), e.machine("nova", "c3")
	b := e.bot("abcd1234", src.node.ID)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupAuto, "", 4)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado atual"))
	fs.cmdErr[protocol.TypeDelete] = errors.New("disco ocupado")
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("zip!"))
	e.agent(tgt, 50)

	if err := e.svc.Restore(context.Background(), b.ID, srcBackup, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != tgt.node.ID {
		t.Fatalf("bot %+v", got)
	}
	if ids := e.tombstones(src.node.ID); len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("the old copy that could not be deleted is not tombstoned: %v", ids)
	}
}

func TestRestoreSameNodeMarksCodeWhenVersionGone(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	e.versions(b.ID, verNew)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupManual, verOld, 4) // verOld was dropped since
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado"))
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("zip!"))

	if err := e.svc.Restore(context.Background(), b.ID, srcBackup, ""); err != nil {
		t.Fatal(err)
	}
	bk, _ := e.st.GetBackup(srcBackup)
	at, ok, err := e.st.CodeRestoredAt(b.ID)
	if !ok || err != nil || at.Unix() != bk.CreatedAt.Unix() {
		t.Fatalf("mark %v %v %v", at, ok, err)
	}
	if v, err := e.st.CurrentVersion(b.ID); err == nil {
		t.Fatalf("version %s still current", v.ID)
	}
}

func TestRestoreSameNodeFailureAfterSwapStillPointsVersion(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	e.versions(b.ID, verOld, verNew)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupManual, verOld, 4)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado"))
	fs.restoreErr = errors.New(protocol.RestoreSwappedPrefix + "não foi possível concluir a configuração do bot: x")
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("zip!"))
	ev := e.captureEvents()

	err := e.svc.Restore(context.Background(), b.ID, srcBackup, "")
	if err == nil || !strings.HasPrefix(err.Error(), "Arquivos restaurados, mas ") {
		t.Fatalf("%v", err)
	}
	if phase, msg := lastPhase(ev.of("restore")); phase != "failed" || msg != err.Error() {
		t.Fatalf("%q %q", phase, msg)
	}
	if v, _ := e.st.CurrentVersion(b.ID); v.ID != verOld {
		t.Fatalf("current version %+v: the files are the backup's", v)
	}
	// A failure before the swap leaves the pointer alone.
	if err := e.st.SetCurrentVersion(b.ID, verNew); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	fs.restoreErr = errors.New("Falha ao restaurar o backup; o bot foi mantido como estava: x")
	fs.mu.Unlock()
	if err := e.svc.Restore(context.Background(), b.ID, srcBackup, ""); err == nil {
		t.Fatal("restore succeeded")
	}
	if v, _ := e.st.CurrentVersion(b.ID); v.ID != verNew {
		t.Fatalf("current version %+v moved on a failure before the swap", v)
	}
}

func TestRestoreSafetyBackupFailureAborts(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupManual, "", 10)
	fs := e.agent(src, 50)
	fs.archive = failArchive("Espaço em disco insuficiente para copiar o banco data.db.")
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("0123456789"))
	ev := e.captureEvents()

	err := e.svc.Restore(context.Background(), b.ID, srcBackup, "")
	if err == nil || !strings.Contains(err.Error(), "backup de segurança") || !strings.Contains(err.Error(), "Espaço em disco insuficiente") {
		t.Fatalf("%v", err)
	}
	if got := fs.tunnels(); len(got) != 1 || got[0] != protocol.TunnelArchive {
		t.Fatalf("restore went on: %v", got)
	}
	if phase, msg := lastPhase(ev.of("restore")); phase != "failed" || msg != err.Error() {
		t.Fatalf("%q %q", phase, msg)
	}
	if e.svc.Jobs.Busy(b.ID) || e.svc.isProtected(srcBackup) {
		t.Fatal("lock or protection leaked")
	}
}

// lostBot is an archive handler for a machine that does not have the bot: the agent's
// not-found answer (a machine reinstalled from a panel backup).
func lostBot(c *websocket.Conn) { _ = tunnel.CloseErr(c, protocol.MsgBotNotFound) }

// A restore onto the bot's own machine, which answers that it does not have the bot (the bot
// lived on a panel machine reinstalled from a panel backup), creates the bot there.
func TestRestoreSameNodeRecreatesMissingBot(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("principal", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	zip := randBytes(t, 32<<10)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupAuto, "", int64(len(zip)))
	fs := e.agent(src, 50)
	fs.archive = lostBot
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, zip)
	ev := e.captureEvents()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.svc.Restore(ctx, b.ID, srcBackup, ""); err != nil {
		t.Fatal(err)
	}
	data, args, confirms := fs.restores()
	if len(confirms) != 1 {
		t.Fatalf("confirms %d", len(confirms))
	}
	tid := confirms[0].TunnelID
	if a := args[tid]; !a.Create || a.Spec == nil || a.Spec.ID != b.ID || !bytes.Equal(data[tid], zip) {
		t.Fatalf("args %+v, %d bytes", a, len(data[tid]))
	}
	if cmds := fs.commands(); len(cmds) != 0 {
		t.Fatalf("commands %v", cmds)
	}
	list, _ := e.st.ListBackups(b.ID)
	for _, x := range list {
		if x.Kind == store.BackupSafety {
			t.Fatalf("failed safety record kept: %+v", x)
		}
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != src.node.ID {
		t.Fatalf("node changed: %+v", got)
	}
	if phase, _ := lastPhase(ev.of("restore")); phase != "done" {
		t.Fatalf("restore events: %+v", ev.of("restore"))
	}
}

// Any other safety-backup failure still stops the restore before anything changes.
func TestRestoreSameNodeOtherSafetyFailureAborts(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("principal", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupAuto, "", 4)
	fs := e.agent(src, 50)
	fs.archive = func(c *websocket.Conn) { _ = tunnel.CloseErr(c, "Bot não encontrado na pasta antiga.") }
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("dado"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := e.svc.Restore(ctx, b.ID, srcBackup, "")
	if err == nil || !strings.Contains(err.Error(), "backup de segurança") {
		t.Fatalf("err %v", err)
	}
	if _, _, confirms := fs.restores(); len(confirms) != 0 {
		t.Fatal("restored anyway")
	}
}

// Restoring elsewhere a bot its online machine no longer has: no safety backup, no stop on
// the old machine (there is nothing to stop), the bot moves to the chosen machine.
func TestRestoreElsewhereWhenOldMachineLostBot(t *testing.T) {
	e := newEnv(t)
	src, hold, tgt := e.machine("principal", "c1"), e.machine("guarda", "c2"), e.machine("nova", "c3")
	b := e.bot("abcd1234", src.node.ID)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupAuto, "", 4)
	fs := e.agent(src, 50)
	fs.archive = lostBot
	fs.cmdErr[protocol.TypeDelete] = errors.New(protocol.MsgBotNotFound)
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("dado"))
	ft := e.agent(tgt, 50)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.svc.Restore(ctx, b.ID, srcBackup, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != tgt.node.ID {
		t.Fatalf("bot %+v", got)
	}
	for _, c := range fs.commands() {
		if strings.HasPrefix(c, protocol.TypeStop) {
			t.Fatalf("stop sent to the machine without the bot: %v", fs.commands())
		}
	}
	if _, _, confirms := ft.restores(); len(confirms) != 1 {
		t.Fatal("no restore on the new machine")
	}
	// The old machine answered the delete with not-found: its copy is gone, no tombstone kept.
	if ids := e.tombstones(src.node.ID); len(ids) != 0 {
		t.Fatalf("tombstones left on the old machine: %v", ids)
	}
}
