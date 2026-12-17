package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"litehost/internal/protocol"
)

type logCollector struct {
	mu   sync.Mutex
	logs []protocol.LogLine
}

func (c *logCollector) emit(e protocol.Envelope) {
	var l protocol.LogLine
	if e.Type != protocol.TypeLog || e.ID != "" || e.Decode(&l) != nil {
		panic("bad envelope")
	}
	c.mu.Lock()
	c.logs = append(c.logs, l)
	c.mu.Unlock()
}

func (c *logCollector) snapshot() []protocol.LogLine {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.LogLine(nil), c.logs...)
}

func testLayout(t *testing.T) Layout {
	d := t.TempDir()
	return Layout{DataRoot: d, EtcRoot: d, UnitDir: d}
}

func TestLogSubscribeInstallFailed(t *testing.T) {
	lay := testLayout(t)
	id := "abcd1234"
	var sb strings.Builder
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&sb, "line %d\n", i)
	}
	p := lay.InstallLogPath(id)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(sb.String()), 0o644)
	br := &logBlockRunner{started: make(chan struct{}, 4), ended: make(chan struct{}, 4)}
	cc := &logCollector{}
	m := &LogManager{R: br, Lay: lay, Emit: cc.emit, Status: func(string) protocol.BotStatus { return protocol.StatusInstallFailed }}
	m.Subscribe(id)
	// I3: the install tail is replayed AND the journal is followed, so the bot's output
	// shows up once a fixed zip installs, without reloading the page.
	select {
	case <-br.started:
	case <-time.After(2 * time.Second):
		t.Fatal("journal follower not started for an install_failed bot")
	}
	got := cc.snapshot()
	if len(got) != 500 || got[0].Line != "line 101" || got[499].Line != "line 600" || got[0].Source != "install" || got[0].BotID != id || got[0].Time == 0 {
		t.Fatalf("got %d lines", len(got))
	}
	br.mu.Lock()
	call := br.calls[0]
	br.mu.Unlock()
	// Only new output: the old version's last lines would read as if the failed install ran.
	if call != "journalctl -u litehost-bot-abcd1234.service -n 0 -f -o cat --no-pager" {
		t.Fatalf("call %q", call)
	}
	m.Unsubscribe(id)
	<-br.ended
}

// subscribeDone subscribes id and waits until the (immediately ending) stream is gone.
func subscribeDone(t *testing.T, m *LogManager, id string) {
	t.Helper()
	m.Subscribe(id)
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		_, live := m.subs[id]
		m.mu.Unlock()
		if !live {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("subscription did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLogInstallMissingAndSymlink(t *testing.T) {
	lay := testLayout(t)
	id := "abcd1234"
	cc := &logCollector{}
	m := &LogManager{R: &FakeRunner{}, Lay: lay, Emit: cc.emit, Status: func(string) protocol.BotStatus { return protocol.StatusInstallFailed }}
	subscribeDone(t, m, id)
	if len(cc.snapshot()) != 0 {
		t.Fatal("missing file must emit nothing")
	}
	target := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(target, []byte("secret\n"), 0o644)
	p := lay.InstallLogPath(id)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.Symlink(target, p); err != nil {
		t.Skip("symlink unsupported")
	}
	subscribeDone(t, m, id)
	if len(cc.snapshot()) != 0 {
		t.Fatal("symlink must not be followed")
	}
}

type logBlockRunner struct {
	mu      sync.Mutex
	calls   []string
	started chan struct{}
	ended   chan struct{}
	lines   []string
}

func (b *logBlockRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return nil, nil
}

func (b *logBlockRunner) Stream(ctx context.Context, onLine func(string), name string, args ...string) error {
	b.mu.Lock()
	b.calls = append(b.calls, name+" "+strings.Join(args, " "))
	b.mu.Unlock()
	for _, l := range b.lines {
		onLine(l)
	}
	b.started <- struct{}{}
	<-ctx.Done()
	b.ended <- struct{}{}
	return ctx.Err()
}

func TestLogSubscribeIdempotent(t *testing.T) {
	br := &logBlockRunner{started: make(chan struct{}, 4), ended: make(chan struct{}, 4), lines: []string{"hello", strings.Repeat("x", 9000)}}
	cc := &logCollector{}
	m := &LogManager{R: br, Lay: testLayout(t), Emit: cc.emit, Status: func(string) protocol.BotStatus { return protocol.StatusRunning }}
	m.Subscribe("abcd1234")
	m.Subscribe("abcd1234")
	m.Subscribe("../evil") // invalid: ignored
	<-br.started
	br.mu.Lock()
	n := len(br.calls)
	call := br.calls[0]
	br.mu.Unlock()
	if n != 1 || call != "journalctl -u litehost-bot-abcd1234.service -n 500 -f -o cat --no-pager" {
		t.Fatalf("calls %v", br.calls)
	}
	got := cc.snapshot()
	if len(got) != 2 || got[0].Source != "bot" || got[0].Line != "hello" || len(got[1].Line) != maxLogLine {
		t.Fatalf("lines %d", len(got))
	}
	m.Unsubscribe("abcd1234")
	select {
	case <-br.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("stream not cancelled")
	}
	m.Unsubscribe("abcd1234") // no-op
	m.Unsubscribe("nope")
}

func TestLogStreamEndRemovesEntryAndUnsubscribeAll(t *testing.T) {
	fr := &FakeRunner{}
	m := &LogManager{R: fr, Lay: testLayout(t), Emit: func(protocol.Envelope) {}, Status: func(string) protocol.BotStatus { return protocol.StatusRunning }}
	m.Subscribe("abcd1234")
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		n := len(m.subs)
		m.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("entry not removed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	br := &logBlockRunner{started: make(chan struct{}, 4), ended: make(chan struct{}, 4)}
	m2 := &LogManager{R: br, Lay: testLayout(t), Emit: func(protocol.Envelope) {}, Status: func(string) protocol.BotStatus { return protocol.StatusRunning }}
	m2.Subscribe("abcd1234")
	m2.Subscribe("efgh5678")
	<-br.started
	<-br.started
	m2.UnsubscribeAll()
	<-br.ended
	<-br.ended
}
