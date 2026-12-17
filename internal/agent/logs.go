package agent

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"litehost/internal/protocol"
)

const (
	maxLogLine      = 8 * 1024
	installTailRead = 2 * 1024 * 1024
	installTailN    = 500
)

// JournalArgs returns the journalctl arguments that follow a bot's unit.
func JournalArgs(unit string) []string { return journalArgs(unit, "500") }

func journalArgs(unit, lines string) []string {
	return []string{"-u", unit, "-n", lines, "-f", "-o", "cat", "--no-pager"}
}

// LogManager streams bot logs to the panel, one journalctl process per subscribed bot.
type LogManager struct {
	R      Runner
	Lay    Layout
	Emit   func(protocol.Envelope)
	Status func(id string) protocol.BotStatus

	mu   sync.Mutex
	subs map[string]*logSub
}

type logSub struct{ cancel context.CancelFunc }

func truncateLine(s string) string {
	if len(s) <= maxLogLine {
		return s
	}
	cut := maxLogLine
	for i := 0; i < utf8.UTFMax && cut > 0 && !utf8.RuneStart(s[cut]); i++ {
		cut-- // don't split a multi-byte rune
	}
	s = s[:cut]
	return s
}

func (m *LogManager) emitLine(id, source, line string, ms int64) {
	env, err := protocol.NewEnvelope("", protocol.TypeLog, protocol.LogLine{
		BotID: id, Source: source, Line: truncateLine(line), Time: ms,
	})
	if err == nil {
		m.Emit(env)
	}
}

// Subscribe starts streaming id's logs. Idempotent; invalid ids are ignored. It registers
// the subscription before anything slow (the status check runs in the stream goroutine), so
// a following Unsubscribe always finds it (M1). For an install_failed bot it replays the
// install tail and then follows only new journal output, so the bot's output appears as
// soon as a fixed version installs (I3).
func (m *LogManager) Subscribe(id string) {
	if !protocol.ValidBotID(id) {
		return
	}
	m.mu.Lock()
	if m.subs == nil {
		m.subs = map[string]*logSub{}
	}
	if _, ok := m.subs[id]; ok {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	sub := &logSub{cancel: cancel}
	m.subs[id] = sub
	m.mu.Unlock()

	go func() {
		args := JournalArgs(m.Lay.UnitName(id))
		if m.Status != nil && m.Status(id) == protocol.StatusInstallFailed {
			m.emitInstallLog(id)
			args = journalArgs(m.Lay.UnitName(id), "0")
		}
		if ctx.Err() == nil {
			_ = m.R.Stream(ctx, func(line string) {
				m.emitLine(id, "bot", line, time.Now().UnixMilli())
			}, "journalctl", args...)
		}
		cancel()
		m.mu.Lock()
		if m.subs[id] == sub {
			delete(m.subs, id)
		}
		m.mu.Unlock()
	}()
}

// Unsubscribe stops streaming id's logs; unknown ids are a no-op.
func (m *LogManager) Unsubscribe(id string) {
	m.mu.Lock()
	sub := m.subs[id]
	delete(m.subs, id)
	m.mu.Unlock()
	if sub != nil {
		sub.cancel()
	}
}

// UnsubscribeAll stops every stream (used when the panel disconnects).
func (m *LogManager) UnsubscribeAll() {
	m.mu.Lock()
	subs := m.subs
	m.subs = nil
	m.mu.Unlock()
	for _, s := range subs {
		s.cancel()
	}
}

// emitInstallLog sends the last 500 lines of install.log. It never follows
// symlinks and reads at most the last 2 MB.
func (m *LogManager) emitInstallLog(id string) {
	path := m.Lay.InstallLogPath(id)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || !os.SameFile(fi, st) {
		return
	}
	size := fi.Size()
	var off int64
	if size > installTailRead {
		off = size - installTailRead
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, installTailRead))
	if err != nil {
		return
	}
	if off > 0 { // drop the partial first line
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		} else {
			return
		}
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(data) == 0 {
		return
	}
	if len(lines) > installTailN {
		lines = lines[len(lines)-installTailN:]
	}
	now := time.Now().UnixMilli()
	for _, l := range lines {
		m.emitLine(id, "install", strings.TrimSuffix(l, "\r"), now)
	}
}
