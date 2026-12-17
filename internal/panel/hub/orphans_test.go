package hub_test

import (
	"testing"
	"time"

	"litehost/internal/panel/jobs"
	"litehost/internal/protocol"
)

func TestReconcileDeletesOrphanBot(t *testing.T) {
	f := setup(t)
	f.h.SetJobs(jobs.New())
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning) // its own
	f.addBot(t, "bot00003", other.ID, protocol.StatusRunning)  // moved to another machine
	a := f.connect(t, f.node.ID, f.token,
		protocol.BotState{ID: "bot00001", Status: protocol.StatusRunning},
		protocol.BotState{ID: "bot00003", Status: protocol.StatusRunning},
		protocol.BotState{ID: "zzzzzzzz", Status: protocol.StatusStopped}, // unknown to the panel
	)
	for _, want := range []string{"bot00003", "zzzzzzzz"} {
		env := expectEnv(t, a, protocol.TypeDelete)
		if got := botRef(t, env); got != want {
			t.Fatalf("delete for %q, want %q", got, want)
		}
		_ = a.Reply(env.ID, struct{}{}, "")
	}
	if env, err := a.Expect(protocol.TypeDelete, 300*time.Millisecond); err == nil {
		t.Fatalf("its own bot deleted: %s", botRef(t, env))
	}
	// The panel's records are untouched: the moved bot still lives on the other machine.
	if b, err := f.st.GetBot("bot00003"); err != nil || b.NodeID != other.ID {
		t.Fatalf("%v %+v", err, b)
	}
	if _, err := f.st.GetBot("bot00001"); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileSkipsBotWithRunningJob(t *testing.T) {
	f := setup(t)
	j := jobs.New()
	f.h.SetJobs(j)
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "bot00003", other.ID, protocol.StatusRunning) // being moved here right now
	unlock, ok := j.TryLock("bot00003", "move")
	if !ok {
		t.Fatal("lock")
	}
	defer unlock()
	a := f.connect(t, f.node.ID, f.token,
		protocol.BotState{ID: "bot00003", Status: protocol.StatusInstalling},
		protocol.BotState{ID: "zzzzzzzz", Status: protocol.StatusStopped},
	)
	// Bots are handled in hello order: once the unknown bot's delete arrives, the busy one
	// was already skipped.
	env := expectEnv(t, a, protocol.TypeDelete)
	if got := botRef(t, env); got != "zzzzzzzz" {
		t.Fatalf("deleted %q while its job runs", got)
	}
	_ = a.Reply(env.ID, struct{}{}, "")
	if env, err := a.Expect(protocol.TypeDelete, 300*time.Millisecond); err == nil {
		t.Fatalf("second delete: %s", botRef(t, env))
	}
	if !j.Busy("bot00003") || j.Running("bot00003") != "move" {
		t.Fatal("the running job's lock was touched")
	}
}

func TestReconcileWithoutJobsDeletesNothing(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "zzzzzzzz", Status: protocol.StatusStopped})
	if env, err := a.Expect(protocol.TypeDelete, 300*time.Millisecond); err == nil {
		t.Fatalf("delete without a job lock: %s", botRef(t, env))
	}
}
