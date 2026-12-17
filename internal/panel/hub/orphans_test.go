package hub_test

import (
	"slices"
	"testing"
	"time"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/jobs"
	"litehost/internal/protocol"
)

func (f *fixture) tombstones(t *testing.T, nodeID string) []string {
	t.Helper()
	ids, err := f.st.ListTombstones(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func noDelete(t *testing.T, a interface {
	Expect(string, time.Duration) (protocol.Envelope, error)
}) {
	t.Helper()
	if env, err := a.Expect(protocol.TypeDelete, 300*time.Millisecond); err == nil {
		t.Fatalf("unexpected delete: %s", botRef(t, env))
	}
}

func TestReconnectDeletesTombstonedBots(t *testing.T) {
	f := setup(t)
	f.h.SetJobs(jobs.New())
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning) // its own
	f.addBot(t, "bot00003", other.ID, protocol.StatusRunning)  // moved away while this one was offline
	for _, id := range []string{"bot00003", "gone0001"} {      // gone0001: deleted with its machine offline
		if _, err := f.st.AddTombstone(id, f.node.ID); err != nil {
			t.Fatal(err)
		}
	}
	a := f.connect(t, f.node.ID, f.token,
		protocol.BotState{ID: "bot00001", Status: protocol.StatusRunning},
		protocol.BotState{ID: "bot00003", Status: protocol.StatusRunning},
		protocol.BotState{ID: "gone0001", Status: protocol.StatusStopped},
	)
	for _, want := range []string{"bot00003", "gone0001"} {
		env := expectEnv(t, a, protocol.TypeDelete)
		if got := botRef(t, env); got != want {
			t.Fatalf("delete for %q, want %q", got, want)
		}
		_ = a.Reply(env.ID, struct{}{}, "")
	}
	noDelete(t, a)
	waitFor(t, "tombstones cleared", func() bool { return len(f.tombstones(t, f.node.ID)) == 0 })
	// The panel's records are untouched: the moved bot still lives on the other machine.
	if b, err := f.st.GetBot("bot00003"); err != nil || b.NodeID != other.ID {
		t.Fatalf("%v %+v", err, b)
	}
}

func TestReconnectKeepsTombstoneWhenDeleteFails(t *testing.T) {
	f := setup(t)
	f.h.SetJobs(jobs.New())
	if _, err := f.st.AddTombstone("gone0001", f.node.ID); err != nil {
		t.Fatal(err)
	}
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "gone0001", Status: protocol.StatusStopped})
	env := expectEnv(t, a, protocol.TypeDelete)
	_ = a.Reply(env.ID, nil, "disco cheio")
	time.Sleep(200 * time.Millisecond)
	if got := f.tombstones(t, f.node.ID); !slices.Equal(got, []string{"gone0001"}) {
		t.Fatalf("tombstone after a failed delete: %v", got)
	}
	// The next connection tries again and clears it.
	a.Close()
	waitFor(t, "offline", func() bool { return !f.h.Online(f.node.ID) })
	a = f.connect(t, f.node.ID, f.token)
	env = expectEnv(t, a, protocol.TypeDelete)
	if botRef(t, env) != "gone0001" {
		t.Fatal("wrong bot")
	}
	_ = a.Reply(env.ID, struct{}{}, "")
	waitFor(t, "tombstone cleared", func() bool { return len(f.tombstones(t, f.node.ID)) == 0 })
}

func TestReconnectLeavesUnknownBotsAlone(t *testing.T) {
	// E.g. the panel's database was restored from an older copy: bots created since are
	// unknown to it, and only a tombstone may delete a bot from a machine.
	f := setup(t)
	f.h.SetJobs(jobs.New())
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "bot00003", other.ID, protocol.StatusRunning)
	a := f.connect(t, f.node.ID, f.token,
		protocol.BotState{ID: "zzzzzzzz", Status: protocol.StatusRunning},
		protocol.BotState{ID: "bot00003", Status: protocol.StatusRunning},
	)
	noDelete(t, a)
}

func TestReconnectSkipsTombstoneWithRunningJob(t *testing.T) {
	f := setup(t)
	j := jobs.New()
	f.h.SetJobs(j)
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "bot00003", other.ID, protocol.StatusRunning) // being moved here right now
	for _, id := range []string{"bot00003", "gone0001"} {
		if _, err := f.st.AddTombstone(id, f.node.ID); err != nil {
			t.Fatal(err)
		}
	}
	unlock, ok := j.TryLock("bot00003", "move")
	if !ok {
		t.Fatal("lock")
	}
	defer unlock()
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "bot00003", Status: protocol.StatusInstalling})
	// Tombstones are handled oldest first: once gone0001's delete arrives, the busy one was skipped.
	env := expectEnv(t, a, protocol.TypeDelete)
	if got := botRef(t, env); got != "gone0001" {
		t.Fatalf("deleted %q while its job runs", got)
	}
	_ = a.Reply(env.ID, struct{}{}, "")
	noDelete(t, a)
	waitFor(t, "gone0001 cleared", func() bool { return slices.Equal(f.tombstones(t, f.node.ID), []string{"bot00003"}) })
	if !j.Busy("bot00003") || j.Running("bot00003") != "move" {
		t.Fatal("the running job's lock was touched")
	}
}

func TestReconnectDropsTombstoneOfBotLivingThere(t *testing.T) {
	f := setup(t)
	f.h.SetJobs(jobs.New())
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning) // moved back here since
	if _, err := f.st.AddTombstone("bot00001", f.node.ID); err != nil {
		t.Fatal(err)
	}
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "bot00001", Status: protocol.StatusRunning})
	waitFor(t, "tombstone dropped", func() bool { return len(f.tombstones(t, f.node.ID)) == 0 })
	noDelete(t, a)
}

func TestReconnectWithoutJobsDeletesNothing(t *testing.T) {
	f := setup(t)
	if _, err := f.st.AddTombstone("gone0001", f.node.ID); err != nil {
		t.Fatal(err)
	}
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "gone0001", Status: protocol.StatusStopped})
	noDelete(t, a)
}

func TestRehomeBotMovesLogSubscription(t *testing.T) {
	f := setup(t)
	other, otherTok := f.addNode(t, "vps2")
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning)
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "bot00001", Status: protocol.StatusRunning})
	b2 := f.connect(t, other.ID, otherTok)
	br := f.browser(t)
	br.send(t, "logs.subscribe", "bot00001")
	expectEnv(t, a, protocol.TypeLogsSub)
	// The old machine's lines are accepted (and the answer cached) before the move.
	_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "antes", Time: 1})
	br.expect(t, func(e hub.Event) bool { return e.Type == "log" && e.Log.Line == "antes" })
	// The new machine's line before the switch is refused (and cached as not its bot).
	_ = b2.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "cedo", Time: 2})
	time.Sleep(100 * time.Millisecond)

	if err := f.st.SetBotNode("bot00001", other.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	f.h.RehomeBot("bot00001", other.ID)
	if env := expectEnv(t, a, protocol.TypeLogsUnsub); botRef(t, env) != "bot00001" {
		t.Fatal("wrong bot unsubscribed")
	}
	if env := expectEnv(t, b2, protocol.TypeLogsSub); botRef(t, env) != "bot00001" {
		t.Fatal("wrong bot subscribed")
	}
	_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "velha", Time: 3})
	_ = b2.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "nova", Time: 4})
	ev := br.expect(t, func(e hub.Event) bool { return e.Type == "log" })
	if ev.Log.Line != "nova" || ev.NodeID != other.ID {
		t.Fatalf("after the move got %q from %s", ev.Log.Line, ev.NodeID)
	}
	// A reconnect of the new machine replays the subscription there.
	b2.Close()
	waitFor(t, "offline", func() bool { return !f.h.Online(other.ID) })
	b2 = f.connect(t, other.ID, otherTok)
	if env := expectEnv(t, b2, protocol.TypeLogsSub); botRef(t, env) != "bot00001" {
		t.Fatal("subscription not replayed on the new machine")
	}
}

// The agent's not-found answer to the delete means the copy is already gone (a machine
// reinstalled, or a bot it lost): that is what the tombstone asked for, so it is cleared.
func TestReconnectClearsTombstoneWhenBotAlreadyGone(t *testing.T) {
	f := setup(t)
	f.h.SetJobs(jobs.New())
	if _, err := f.st.AddTombstone("gone0001", f.node.ID); err != nil {
		t.Fatal(err)
	}
	a := f.connect(t, f.node.ID, f.token)
	env := expectEnv(t, a, protocol.TypeDelete)
	if botRef(t, env) != "gone0001" {
		t.Fatal("wrong bot")
	}
	_ = a.Reply(env.ID, nil, protocol.MsgBotNotFound)
	waitFor(t, "tombstone cleared", func() bool { return len(f.tombstones(t, f.node.ID)) == 0 })
}
