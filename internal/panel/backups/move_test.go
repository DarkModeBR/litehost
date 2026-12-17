package backups

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

func TestMoveCarriesDataAndSwitchesNode(t *testing.T) {
	e := newEnv(t)
	src, tgt := e.machine("origem", "c1"), e.machine("destino", "c2")
	b := e.bot("abcd1234", src.node.ID)
	if err := e.st.SetEnv(b.ID, map[string]string{"TOKEN": "x"}); err != nil {
		t.Fatal(err)
	}
	// Its site goes along: the bot gets PORT on the new machine too.
	if err := e.st.SetBotSite(b.ID, store.Site{Enabled: true, Slug: "site", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	e.okBackupOf(srcBackup, b.ID, tgt.node.ID, store.BackupAuto, "", 10) // held where the bot goes
	data := randBytes(t, 512<<10)
	fs := e.agent(src, 50)
	fs.archive = sendArchive(data)
	ft := e.agent(tgt, 50)
	ev := e.captureEvents()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.svc.Move(ctx, b.ID, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.st.GetBot(b.ID)
	if got.NodeID != tgt.node.ID || got.Status != protocol.StatusInstalling || got.Enabled != b.Enabled {
		t.Fatalf("bot %+v", got)
	}
	if cmds := fs.commands(); strings.Join(cmds, ",") != "bot.stop:abcd1234,bot.delete:abcd1234" {
		t.Fatalf("source commands %v", cmds)
	}
	if cmds := ft.commands(); len(cmds) != 0 {
		t.Fatalf("target commands %v", cmds)
	}
	restored, args, confirms := ft.restores()
	if len(confirms) != 1 || !bytes.Equal(restored[confirms[0].TunnelID], data) {
		t.Fatalf("restore on target: %d confirms", len(confirms))
	}
	if a := args[confirms[0].TunnelID]; !a.Create || a.Spec == nil || a.Spec.ID != b.ID || !a.Spec.Enabled || a.Env["TOKEN"] != "x" ||
		a.Env["PORT"] != "3000" {
		t.Fatalf("args %+v", a)
	}
	// The bot's backups stay valid (the next backup picks a holder other than its new machine).
	if bk, err := e.st.GetBackup(srcBackup); err != nil || bk.Status != store.BackupOK {
		t.Fatalf("%v %+v", err, bk)
	}
	if phase, _ := lastPhase(ev.of("move")); phase != "done" {
		t.Fatalf("events %+v", ev.of("move"))
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("lock leaked")
	}
}

func TestMoveFailureRestartsOnSource(t *testing.T) {
	e := newEnv(t)
	src, tgt := e.machine("origem", "c1"), e.machine("destino", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive(randBytes(t, 64<<10))
	ft := e.agent(tgt, 50)
	ft.restoreErr = errors.New("Espaço em disco insuficiente para restaurar o backup.")
	ev := e.captureEvents()

	err := e.svc.Move(context.Background(), b.ID, tgt.node.ID)
	if err == nil || err.Error() != "Espaço em disco insuficiente para restaurar o backup." {
		t.Fatalf("%v", err)
	}
	// The half-created bot is removed from the target and the bot runs again on its machine.
	if cmds := ft.commands(); strings.Join(cmds, ",") != "bot.delete:abcd1234" {
		t.Fatalf("target commands %v", cmds)
	}
	if cmds := fs.commands(); strings.Join(cmds, ",") != "bot.stop:abcd1234,bot.start:abcd1234" {
		t.Fatalf("source commands %v", cmds)
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != src.node.ID {
		t.Fatalf("node switched: %+v", got)
	}
	if phase, msg := lastPhase(ev.of("move")); phase != "failed" || msg != err.Error() {
		t.Fatalf("%q %q", phase, msg)
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("lock leaked")
	}
}

func TestMoveRequiresOnlineSource(t *testing.T) {
	e := newEnv(t)
	src, tgt := e.machine("origem", "c1"), e.machine("destino", "c2")
	b := e.bot("abcd1234", src.node.ID)
	ft := e.agent(tgt, 50)
	err := e.svc.Move(context.Background(), b.ID, tgt.node.ID)
	if !errors.Is(err, ErrSourceOffline) ||
		err.Error() != "A máquina atual do bot está offline. Use Restaurar em outra máquina a partir de um backup." {
		t.Fatalf("%v", err)
	}
	if len(ft.tunnels()) != 0 || len(ft.commands()) != 0 {
		t.Fatal("the target was touched")
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("lock leaked")
	}
}

func TestMoveRejectsTargetWithoutRAM(t *testing.T) {
	e := newEnv(t)
	src, tgt := e.machine("origem", "c1"), e.machine("destino", "c2")
	b := e.bot("abcd1234", src.node.ID)
	full := store.Bot{ID: "full0001", Name: "grande", NodeID: tgt.node.ID, Language: protocol.LangNode, Entry: "index.js", MemoryMB: 750}
	if err := e.st.CreateBot(full); err != nil {
		t.Fatal(err)
	}
	fs := e.agent(src, 50)
	ft := e.agent(tgt, 50) // 1004 MB − 750 − 150 reserved = 104 MB free < 128 MB
	err := e.svc.Move(context.Background(), b.ID, tgt.node.ID)
	if !errors.Is(err, ErrNoRAM) {
		t.Fatalf("%v", err)
	}
	if len(fs.commands()) != 0 || len(ft.tunnels()) != 0 {
		t.Fatal("something ran")
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("lock leaked")
	}
	// With room it goes through the same check.
	full.MemoryMB = 600
	if err := e.st.UpdateBot(full); err != nil {
		t.Fatal(err)
	}
	fs.archive = sendArchive([]byte("zip"))
	if err := e.svc.Move(context.Background(), b.ID, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
}

// TestJobLockReleasedOnEveryError fails a restore or a move at each step and checks the bot's
// job lock and the backup's protection always end released, a job that started always ends
// with a failed event, and a move or restore elsewhere that failed undoes itself.
func TestJobLockReleasedOnEveryError(t *testing.T) {
	type rig struct {
		e              *env
		b              store.Bot
		src, hold, tgt *fakeAgent
		tgtID, srcID   string
	}
	cases := []struct {
		name    string
		setup   func(r *rig)
		run     func(r *rig) error
		want    string // substring of the error
		started bool   // the job ran (a failed event is expected)
		// commands the target and source machines must have received ("" = none): a failed
		// move/restore elsewhere deletes what it began on the target and restarts the source.
		tgtCmds, srcCmds string
	}{
		{name: "restore: backup unknown", want: "Backup não encontrado.",
			run: func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, "00000000000000ff", "") }},
		{name: "restore: backup failed", want: "não terminou com sucesso",
			setup: func(r *rig) {
				_ = r.e.st.CreateBackup(store.Backup{ID: "00000000000000f1", BotID: r.b.ID, NodeID: r.hold.m.node.ID, Kind: store.BackupAuto})
				_ = r.e.st.FinishBackup("00000000000000f1", 0, "falhou")
			},
			run: func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, "00000000000000f1", "") }},
		{name: "restore: holder offline", want: "A máquina que guarda este backup está offline.",
			setup: func(r *rig) {
				r.hold.a.Close()
				waitFor(r.e.t, "offline", func() bool { return !r.e.h.Online(r.hold.m.node.ID) })
			},
			run: func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, "") }},
		{name: "restore: target unknown", want: "Máquina não encontrada.",
			run: func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, "zzzz0000") }},
		{name: "restore: target offline", want: "A máquina escolhida está offline.",
			setup: func(r *rig) {
				r.tgt.a.Close()
				waitFor(r.e.t, "offline", func() bool { return !r.e.h.Online(r.tgtID) })
			},
			run: func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, r.tgtID) }},
		{name: "restore: safety backup fails", want: "backup de segurança", started: true,
			setup: func(r *rig) { r.src.archive = failArchive("disco cheio") },
			run:   func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, "") }},
		{name: "restore: holder lost the file", want: "Backup não encontrado nesta máquina.", started: true,
			setup: func(r *rig) { r.hold.mu.Lock(); delete(r.hold.stored, srcBackup); r.hold.mu.Unlock() },
			run:   func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, "") }},
		{name: "restore: agent restore fails", want: "Falha ao restaurar o backup", started: true,
			setup: func(r *rig) {
				r.src.restoreErr = errors.New("Falha ao restaurar o backup; o bot foi mantido como estava: x")
			},
			run: func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, "") }},
		{name: "restore elsewhere: agent restore fails", want: "sem espaço", started: true, tgtCmds: "bot.delete:abcd1234", srcCmds: "bot.stop:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) { r.tgt.restoreErr = errors.New("sem espaço") },
			run:   func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, r.tgtID) }},
		{name: "restore elsewhere: stop fails", want: "parar o bot", started: true, srcCmds: "bot.stop:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) { r.src.cmdErr[protocol.TypeStop] = errors.New("systemctl falhou") },
			run:   func(r *rig) error { return r.e.svc.Restore(context.Background(), r.b.ID, srcBackup, r.tgtID) }},
		{name: "move: same machine", want: "O bot já está nesta máquina.",
			run: func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.srcID) }},
		{name: "move: target offline", want: "A máquina escolhida está offline.",
			setup: func(r *rig) {
				r.tgt.a.Close()
				waitFor(r.e.t, "offline", func() bool { return !r.e.h.Online(r.tgtID) })
			},
			run: func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
		{name: "move: stop fails", want: "parar o bot", started: true, srcCmds: "bot.stop:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) { r.src.cmdErr[protocol.TypeStop] = errors.New("systemctl falhou") },
			run:   func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
		{name: "move: archive fails", want: "banco corrompido", started: true, tgtCmds: "bot.delete:abcd1234", srcCmds: "bot.stop:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) { r.src.archive = failArchive("banco corrompido") },
			run:   func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
		{name: "move: restore fails", want: "sem espaço", started: true, tgtCmds: "bot.delete:abcd1234", srcCmds: "bot.stop:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) { r.tgt.restoreErr = errors.New("sem espaço") },
			run:   func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
		{name: "move: restore fails and restart fails", started: true,
			want:    "sem espaço. Não foi possível religar o bot na máquina atual (systemctl falhou); use Ligar.",
			tgtCmds: "bot.delete:abcd1234", srcCmds: "bot.stop:abcd1234,bot.start:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) {
				r.tgt.restoreErr = errors.New("sem espaço")
				r.src.cmdErr[protocol.TypeStart] = errors.New("systemctl falhou")
			},
			run: func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
		{name: "move: restore fails, restart works on the second try", want: "sem espaço", started: true,
			tgtCmds: "bot.delete:abcd1234", srcCmds: "bot.stop:abcd1234,bot.start:abcd1234,bot.start:abcd1234",
			setup: func(r *rig) {
				r.tgt.restoreErr = errors.New("sem espaço")
				r.src.cmdErr[protocol.TypeStart] = errors.New("systemctl falhou")
				r.src.onCmd = func(typ string) { // the first start fails, the retry works
					if typ == protocol.TypeStart {
						delete(r.src.cmdErr, protocol.TypeStart)
					}
				}
			},
			run: func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
		{name: "move: busy", want: "Já existe uma operação",
			setup: func(r *rig) { r.e.svc.Jobs.TryLock(r.b.ID, "backup") },
			run:   func(r *rig) error { return r.e.svc.Move(context.Background(), r.b.ID, r.tgtID) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			src, hold, tgt := e.machine("origem", "c1"), e.machine("guarda", "c2"), e.machine("destino", "c3")
			b := e.bot("abcd1234", src.node.ID)
			e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupManual, "", 4)
			r := &rig{e: e, b: b, tgtID: tgt.node.ID, srcID: src.node.ID}
			r.src = e.agent(src, 50)
			r.src.archive = sendArchive([]byte("estado"))
			r.hold = e.agent(hold, 50)
			r.hold.setStored(srcBackup, []byte("zip!"))
			r.tgt = e.agent(tgt, 50)
			ev := e.captureEvents()
			if tc.setup != nil {
				tc.setup(r)
			}
			busy := tc.name == "move: busy"
			err := tc.run(r)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			if !busy && e.svc.Jobs.Busy(b.ID) {
				t.Fatal("job lock leaked")
			}
			if busy && e.svc.Jobs.Running(b.ID) != "backup" {
				t.Fatal("the other job's lock was released")
			}
			if e.svc.isProtected(srcBackup) {
				t.Fatal("backup protection leaked")
			}
			job := "restore"
			if strings.HasPrefix(tc.name, "move") {
				job = "move"
			}
			phase, msg := lastPhase(ev.of(job))
			if tc.started && (phase != "failed" || msg != err.Error()) {
				t.Fatalf("events %+v", ev.of(job))
			}
			if !tc.started && phase != "" {
				t.Fatalf("a job that never started sent %+v", ev.of(job))
			}
			if got, _ := e.st.GetBot(b.ID); got.NodeID != src.node.ID {
				t.Fatalf("node switched: %+v", got)
			}
			if cmds := strings.Join(r.tgt.commands(), ","); cmds != tc.tgtCmds {
				t.Fatalf("target commands %q, want %q", cmds, tc.tgtCmds)
			}
			if cmds := strings.Join(r.src.commands(), ","); cmds != tc.srcCmds {
				t.Fatalf("source commands %q, want %q", cmds, tc.srcCmds)
			}
			if strings.Contains(err.Error(), "religar") != strings.Contains(tc.want, "religar") {
				t.Fatalf("restart failure reported wrongly: %v", err)
			}
			// What was begun on the target was deleted (or never begun): no tombstone is left.
			for _, n := range []string{r.tgtID, r.srcID} {
				if ids := e.tombstones(n); len(ids) != 0 {
					t.Fatalf("tombstones left on %s: %v", n, ids)
				}
			}
		})
	}
}

func TestStartRestoreAndMoveRunInBackground(t *testing.T) {
	e := newEnv(t)
	src, hold, tgt := e.machine("origem", "c1"), e.machine("guarda", "c2"), e.machine("destino", "c3")
	b := e.bot("abcd1234", src.node.ID)
	e.okBackupOf(srcBackup, b.ID, hold.node.ID, store.BackupManual, "", 4)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado"))
	fh := e.agent(hold, 50)
	fh.setStored(srcBackup, []byte("zip!"))
	e.agent(tgt, 50)
	ev := e.captureEvents()

	if err := e.svc.StartRestore(b.ID, srcBackup, ""); err != nil {
		t.Fatal(err)
	}
	// The lock is held at once: a second job is refused while the first runs.
	if err := e.svc.StartMove(b.ID, tgt.node.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("second job: %v", err)
	}
	waitFor(t, "restore done", func() bool { p, _ := lastPhase(ev.of("restore")); return p == "done" })
	waitFor(t, "lock released", func() bool { return !e.svc.Jobs.Busy(b.ID) })

	if err := e.svc.StartMove(b.ID, tgt.node.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "move done", func() bool { p, _ := lastPhase(ev.of("move")); return p == "done" })
	waitFor(t, "lock released", func() bool { return !e.svc.Jobs.Busy(b.ID) })
	if got, _ := e.st.GetBot(b.ID); got.NodeID != tgt.node.ID {
		t.Fatalf("%+v", got)
	}
	// Errors found before starting are returned, nothing runs.
	if err := e.svc.StartMove(b.ID, tgt.node.ID); err == nil || err.Error() != "O bot já está nesta máquina." {
		t.Fatalf("%v", err)
	}
}

func TestMoveRetriesDeletingCopyTheTargetStillHolds(t *testing.T) {
	e := newEnv(t)
	e.svc.ghostRetry = 20 * time.Millisecond
	src, tgt := e.machine("origem", "c1"), e.machine("destino", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("arquivos"))
	ft := e.agent(tgt, 50)
	ft.restoreErr = errors.New("A restauração ainda está em andamento nesta máquina; tempo esgotado.")
	ft.mu.Lock()
	ft.cmdErr[protocol.TypeDelete] = errors.New("Já existe uma operação em andamento neste bot.")
	ft.mu.Unlock()

	if err := e.svc.Move(context.Background(), b.ID, tgt.node.ID); err == nil {
		t.Fatal("move succeeded")
	}
	waitFor(t, "retries", func() bool { return len(ft.commands()) >= 3 })
	// Until a delete works, the copy stays tombstoned (deleted at the next reconnect otherwise).
	if ids := e.tombstones(tgt.node.ID); len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("target tombstones %v", ids)
	}
	// The source was started again, as for any failure before the switch.
	if cmds := fs.commands(); strings.Join(cmds, ",") != "bot.stop:abcd1234,bot.start:abcd1234" {
		t.Fatalf("source commands %v", cmds)
	}
	ft.mu.Lock()
	delete(ft.cmdErr, protocol.TypeDelete) // the restore there ended: the delete goes through
	ft.mu.Unlock()
	waitFor(t, "tombstone cleared", func() bool { return len(e.tombstones(tgt.node.ID)) == 0 })
	time.Sleep(200 * time.Millisecond)
	n := len(ft.commands())
	time.Sleep(200 * time.Millisecond)
	if len(ft.commands()) != n {
		t.Fatal("kept deleting after it succeeded")
	}
	for _, c := range ft.commands() {
		if c != protocol.TypeDelete+":"+b.ID {
			t.Fatalf("target commands %v", ft.commands())
		}
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("lock leaked")
	}

	// It never deletes the bot once the bot lives there.
	ft.mu.Lock()
	ft.cmdErr[protocol.TypeDelete] = errors.New("ocupado")
	ft.cmds = nil
	ft.mu.Unlock()
	e.svc.dropGhost(b.ID, tgt.node.ID)
	if err := e.st.SetBotNode(b.ID, tgt.node.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := ft.commands(); len(got) > 2 {
		t.Fatalf("deleted the bot's live copy: %v", got)
	}
}

// TestMoveConfirmLostTombstonesTarget: the target drops off while the panel waits for its
// confirm. The source runs again, and the copy the target may finish is tombstoned and
// deleted when the target reconnects.
func TestMoveConfirmLostTombstonesTarget(t *testing.T) {
	e := newEnv(t)
	e.h.SetJobs(e.svc.Jobs)
	src, tgt := e.machine("origem", "c1"), e.machine("destino", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("arquivos"))
	ft := e.agent(tgt, 50)
	ft.mu.Lock()
	ft.onConfirm = func() { ft.a.Close() } // the connection drops mid-confirm, before any reply
	ft.mu.Unlock()

	err := e.svc.Move(context.Background(), b.ID, tgt.node.ID)
	if err == nil || err.Error() != "A máquina de destino ficou offline." {
		t.Fatalf("%v", err)
	}
	if cmds := fs.commands(); strings.Join(cmds, ",") != "bot.stop:abcd1234,bot.start:abcd1234" {
		t.Fatalf("source commands %v", cmds)
	}
	if got, _ := e.st.GetBot(b.ID); got.NodeID != src.node.ID {
		t.Fatalf("node switched: %+v", got)
	}
	if ids := e.tombstones(tgt.node.ID); len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("target tombstones %v", ids)
	}
	// The target comes back with the copy it finished: the hub deletes it there.
	waitFor(t, "target offline", func() bool { return !e.h.Online(tgt.node.ID) })
	ft2 := e.agent(tgt, 50, protocol.BotState{ID: b.ID, Status: protocol.StatusRunning})
	waitFor(t, "copy deleted", func() bool { return len(ft2.commands()) == 1 })
	if cmds := ft2.commands(); cmds[0] != protocol.TypeDelete+":"+b.ID {
		t.Fatalf("target commands %v", cmds)
	}
	waitFor(t, "tombstone cleared", func() bool { return len(e.tombstones(tgt.node.ID)) == 0 })
	if got, _ := e.st.GetBot(b.ID); got.NodeID != src.node.ID {
		t.Fatalf("the bot's live copy changed: %+v", got)
	}
}
