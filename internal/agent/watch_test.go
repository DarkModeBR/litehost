package agent

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"

	"litehost/internal/protocol"
)

// showBlock renders one unit's block of `systemctl show -p Id -p ActiveState -p SubState`.
func showBlock(id, active, sub string) string {
	return "Id=litehost-bot-" + id + ".service\nActiveState=" + active + "\nSubState=" + sub + "\n"
}

const batchShow = "systemctl show -p Id -p ActiveState -p SubState"

func TestUnitStatusesOneCall(t *testing.T) {
	// Blocks are separated by blank lines; keys may come in any order.
	out := showBlock("aaaa1111", "active", "running") + "\n" +
		"SubState=auto-restart\nActiveState=activating\nId=litehost-bot-bbbb2222.service\n\n" +
		showBlock("cccc3333", "failed", "failed")
	f := (&FakeRunner{}).On("systemctl show", out, nil)
	got, err := newSys(f).UnitStatuses([]string{"aaaa1111", "bbbb2222", "cccc3333", "dddd4444"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]protocol.BotStatus{
		"aaaa1111": protocol.StatusRunning, "bbbb2222": protocol.StatusRestarting, "cccc3333": protocol.StatusFailed,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	wantCall := batchShow + " litehost-bot-aaaa1111.service litehost-bot-bbbb2222.service litehost-bot-cccc3333.service litehost-bot-dddd4444.service"
	if len(f.Calls) != 1 || f.Calls[0] != wantCall {
		t.Fatalf("calls %v", f.Calls)
	}
	f = &FakeRunner{}
	if m, err := newSys(f).UnitStatuses(nil); err != nil || len(m) != 0 || len(f.Calls) != 0 {
		t.Fatalf("empty: %v %v %v", m, err, f.Calls)
	}
	if _, err := newSys(f).UnitStatuses([]string{"../etc"}); err == nil || len(f.Calls) != 0 {
		t.Fatalf("bad id: %v %v", err, f.Calls)
	}
	f = (&FakeRunner{}).On("systemctl show", "", errors.New("boom"))
	if _, err := newSys(f).UnitStatuses([]string{"aaaa1111"}); err == nil {
		t.Fatal("runner error must propagate")
	}
}

// pollRunner scripts a running unit for tid through the batch query.
func pollRunner() *FakeRunner {
	fr := &FakeRunner{}
	fr.On("id -u", "", errors.New("no such user"))
	fr.On(batchShow, showBlock(tid, "active", "running"), nil)
	fr.On("systemctl show", "active\nrunning\n", nil)
	return fr
}

func poll(t *testing.T, d *Deployer) []protocol.BotState {
	t.Helper()
	var got []protocol.BotState
	if err := d.PollStatuses(func(s []protocol.BotState) { got = append(got, s...) }); err != nil {
		t.Fatal(err)
	}
	sort.Slice(got, func(i, j int) bool { return got[i].ID < got[j].ID })
	return got
}

func TestPollStatusesMapsUnitState(t *testing.T) {
	fr := pollRunner()
	e := newDep(t, fr, nil)
	create(t, e, true)
	if got := poll(t, e.d); !reflect.DeepEqual(got, []protocol.BotState{{ID: tid, Status: protocol.StatusRunning}}) {
		t.Fatalf("got %v", got)
	}
	fr.Set(batchShow, showBlock(tid, "failed", "failed"), nil)
	if got := poll(t, e.d); !reflect.DeepEqual(got, []protocol.BotState{{ID: tid, Status: protocol.StatusFailed}}) {
		t.Fatalf("got %v", got)
	}
	fr.Set(batchShow, "", errors.New("systemd hung"))
	if err := e.d.PollStatuses(func([]protocol.BotState) { t.Fatal("must not report on error") }); err == nil {
		t.Fatal("want error")
	}
}

func TestPollStatusesKeepsDeployerState(t *testing.T) {
	fr := pollRunner()
	e := newDep(t, fr, nil)
	create(t, e, true)
	// install_failed is the deployer's own state: never overwritten by the unit's.
	if err := e.d.State.SetInstallFailed(tid, true); err != nil {
		t.Fatal(err)
	}
	n := fr.Count(batchShow)
	if got := poll(t, e.d); !reflect.DeepEqual(got, []protocol.BotState{{ID: tid, Status: protocol.StatusInstallFailed}}) {
		t.Fatalf("got %v", got)
	}
	if fr.Count(batchShow) != n {
		t.Fatal("install_failed bot must not be queried")
	}
	_ = e.d.State.SetInstallFailed(tid, false)
	// A bot busy with an operation (installing, stopping…) is skipped: the operation reports.
	unlock, err := e.d.begin(tid)
	if err != nil {
		t.Fatal(err)
	}
	e.d.setInstalling(tid, true)
	if got := poll(t, e.d); len(got) != 0 {
		t.Fatalf("busy bot reported: %v", got)
	}
	unlock()
	if got := poll(t, e.d); len(got) != 1 || got[0].Status != protocol.StatusRunning {
		t.Fatalf("got %v", got)
	}
}

func TestPollStatusesDropsSampleOvertakenByOperation(t *testing.T) {
	fr := pollRunner()
	var e *depEnv
	hr := &hookRunner{FakeRunner: fr, prefix: batchShow, fn: func() {
		// An operation reports its own status while the poller is sampling.
		e.d.emitStatus(tid, protocol.StatusStopped)
	}}
	e = newDep(t, fr, hr)
	create(t, e, true)
	if got := poll(t, e.d); len(got) != 0 {
		t.Fatalf("stale sample reported: %v", got)
	}
}

func TestStatesUsesOneSystemctlCall(t *testing.T) {
	fr := pollRunner()
	e := newDep(t, fr, nil)
	create(t, e, true)
	single := fr.Count("systemctl show -p ActiveState")
	got := e.d.States(context.Background())
	if !reflect.DeepEqual(got, []protocol.BotState{{ID: tid, Status: protocol.StatusRunning}}) {
		t.Fatalf("got %v", got)
	}
	if fr.Count("systemctl show -p ActiveState") != single {
		t.Fatal("hello must use the batch query")
	}
	// A unit missing from the batch output falls back to the single query.
	fr.Set(batchShow, "", nil)
	if got := e.d.States(context.Background()); len(got) != 1 || got[0].Status != protocol.StatusRunning {
		t.Fatalf("fallback: %v", got)
	}
}

// ---- client side ----

type watchEnv struct {
	fr  *FakeRunner
	dep *Deployer
	c   *Client
}

func startWatchClient(t *testing.T, url string, every, idle time.Duration) *watchEnv {
	t.Helper()
	fr := pollRunner()
	root := t.TempDir()
	lay := Layout{root + "/data", root + "/etc", root + "/units"}
	st, err := LoadState(lay.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(spec(true)); err != nil {
		t.Fatal(err)
	}
	c := &Client{PanelURL: url, Token: "tok", Version: "t1", StatusEvery: every, StatusIdleEvery: idle}
	dep := &Deployer{Lay: lay, Sys: &System{R: fr, Lay: lay}, State: st, Emit: c.Emit}
	c.Ops = dep
	c.HelloInfo = func() protocol.Hello { return protocol.Hello{Bots: dep.States(context.Background())} }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &watchEnv{fr: fr, dep: dep, c: c}
}

func decodeStatus(t *testing.T, e protocol.Envelope) protocol.BotState {
	t.Helper()
	var s protocol.BotState
	if e.Type != protocol.TypeBotStatus || e.Decode(&s) != nil {
		t.Fatalf("want bot.status, got %+v", e)
	}
	return s
}

func TestClientStatusWatcherEmitsOnlyOnChange(t *testing.T) {
	srv, conns, _ := testPanel(t)
	w := startWatchClient(t, srv.URL, 20*time.Millisecond, 20*time.Millisecond)
	c := nextConn(t, conns)
	var h protocol.Hello
	if e := readEnv(t, c); e.Type != protocol.TypeHello || e.Decode(&h) != nil ||
		len(h.Bots) != 1 || h.Bots[0].Status != protocol.StatusRunning {
		t.Fatalf("hello %+v", h)
	}
	// Unchanged status: several ticks pass with no event.
	ticks := w.fr.Count(batchShow)
	waitUntil(t, func() bool { return w.fr.Count(batchShow) >= ticks+3 })
	// The bot crashes between ticks.
	w.fr.Set(batchShow, showBlock(tid, "failed", "failed"), nil)
	if s := decodeStatus(t, readEnv(t, c)); s.ID != tid || s.Status != protocol.StatusFailed {
		t.Fatalf("got %+v", s)
	}
	// systemd restarts it.
	w.fr.Set(batchShow, showBlock(tid, "activating", "auto-restart"), nil)
	if s := decodeStatus(t, readEnv(t, c)); s.Status != protocol.StatusRestarting {
		t.Fatalf("got %+v", s)
	}
	w.fr.Set(batchShow, showBlock(tid, "active", "running"), nil)
	if s := decodeStatus(t, readEnv(t, c)); s.Status != protocol.StatusRunning {
		t.Fatalf("got %+v", s)
	}
	// No duplicate for the same status: the next envelope is the reply to a ping-like command.
	ticks = w.fr.Count(batchShow)
	waitUntil(t, func() bool { return w.fr.Count(batchShow) >= ticks+3 })
	sendCmd(t, c, "z", protocol.TypeMetricsUnsub, `{}`)
	if e := readEnv(t, c); e.Type != protocol.TypeReply || e.ID != "z" {
		t.Fatalf("unexpected event %+v", e)
	}
}

func TestClientStatusWatcherFastWhileMetricsSubscribed(t *testing.T) {
	srv, conns, _ := testPanel(t)
	w := startWatchClient(t, srv.URL, 20*time.Millisecond, time.Hour)
	c := nextConn(t, conns)
	readEnv(t, c) // hello (its snapshot is one batch query)
	before := w.fr.Count(batchShow)
	w.fr.Set(batchShow, showBlock(tid, "failed", "failed"), nil)
	time.Sleep(100 * time.Millisecond)
	if n := w.fr.Count(batchShow) - before; n != 0 {
		t.Fatalf("idle watcher polled %d times within the idle interval", n)
	}
	sendCmd(t, c, "m", protocol.TypeMetricsSub, `{}`)
	var gotReply, gotStatus bool
	for !(gotReply && gotStatus) {
		e := readEnv(t, c)
		switch e.Type {
		case protocol.TypeReply:
			gotReply = true
		case protocol.TypeBotStatus:
			if s := decodeStatus(t, e); s.Status != protocol.StatusFailed {
				t.Fatalf("got %+v", s)
			}
			gotStatus = true
		}
	}
}

func TestClientStatusWatcherSkipsInstalling(t *testing.T) {
	srv, conns, _ := testPanel(t)
	w := startWatchClient(t, srv.URL, 20*time.Millisecond, 20*time.Millisecond)
	unlock, err := w.dep.begin(tid)
	if err != nil {
		t.Fatal(err)
	}
	w.dep.setInstalling(tid, true)
	c := nextConn(t, conns)
	var h protocol.Hello
	if e := readEnv(t, c); e.Decode(&h) != nil || h.Bots[0].Status != protocol.StatusInstalling {
		t.Fatalf("hello %+v", h)
	}
	w.fr.Set(batchShow, showBlock(tid, "inactive", "dead"), nil)
	time.Sleep(150 * time.Millisecond) // ~7 ticks; a busy bot is not even queried
	sendCmd(t, c, "z", protocol.TypeMetricsUnsub, `{}`)
	if e := readEnv(t, c); e.Type != protocol.TypeReply {
		t.Fatalf("installing bot overwritten by unit state: %+v", e)
	}
	unlock()
}

func TestClientEventDuringHelloSnapshotNotLost(t *testing.T) {
	srv, conns, _ := testPanel(t)
	c := &Client{PanelURL: srv.URL, Token: "tok", Version: "t1", Ops: &fakeOps{}}
	c.HelloInfo = func() protocol.Hello {
		// An operation finishes while the snapshot is being taken.
		if env, err := protocol.NewEnvelope("", protocol.TypeBotStatus, protocol.BotState{ID: tid, Status: protocol.StatusFailed}); err == nil {
			c.Emit(env)
		}
		return protocol.Hello{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	conn := nextConn(t, conns)
	if e := readEnv(t, conn); e.Type != protocol.TypeHello {
		t.Fatalf("first frame must be hello: %+v", e)
	}
	if s := decodeStatus(t, readEnv(t, conn)); s.ID != tid || s.Status != protocol.StatusFailed {
		t.Fatalf("got %+v", s)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
