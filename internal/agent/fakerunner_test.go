package agent

import (
	"context"
	"strings"
	"sync"
)

// fakeRule scripts the result of every command whose joined form starts with Prefix.
type fakeRule struct {
	Prefix string
	Out    string
	Err    error
	Lines  []string // lines delivered to Stream's onLine
}

// FakeRunner is a Runner for tests: it records calls and returns scripted results.
// Calls are recorded as name + " " + args joined by " ". The first rule whose
// Prefix matches wins; with no match the call succeeds with empty output.
type FakeRunner struct {
	mu    sync.Mutex
	Calls []string
	Rules []fakeRule
	// Unbounded records the calls made with a context that has no deadline.
	Unbounded []string
}

func (f *FakeRunner) noteDeadline(ctx context.Context, name string, args []string) {
	if _, ok := ctx.Deadline(); !ok {
		f.mu.Lock()
		f.Unbounded = append(f.Unbounded, strings.Join(append([]string{name}, args...), " "))
		f.mu.Unlock()
	}
}

// On scripts output and error for commands starting with prefix.
func (f *FakeRunner) On(prefix, out string, err error) *FakeRunner {
	f.Rules = append(f.Rules, fakeRule{Prefix: prefix, Out: out, Err: err})
	return f
}

// OnStream scripts streamed lines (and final error) for commands starting with prefix.
func (f *FakeRunner) OnStream(prefix string, lines []string, err error) *FakeRunner {
	f.Rules = append(f.Rules, fakeRule{Prefix: prefix, Lines: lines, Err: err})
	return f
}

func (f *FakeRunner) record(name string, args []string) (string, fakeRule) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := strings.Join(append([]string{name}, args...), " ")
	f.Calls = append(f.Calls, call)
	for _, r := range f.Rules {
		if strings.HasPrefix(call, r.Prefix) {
			return call, r
		}
	}
	return call, fakeRule{}
}

func (f *FakeRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	f.noteDeadline(ctx, name, args)
	_, r := f.record(name, args)
	return []byte(r.Out), r.Err
}

func (f *FakeRunner) Stream(ctx context.Context, onLine func(string), name string, args ...string) error {
	_, r := f.record(name, args)
	for _, l := range r.Lines {
		onLine(l)
	}
	return r.Err
}

// Set replaces the output and error of the rule for prefix (adding it if absent).
// Safe to call while the runner is in use.
func (f *FakeRunner) Set(prefix, out string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Rules {
		if f.Rules[i].Prefix == prefix {
			f.Rules[i].Out, f.Rules[i].Err = out, err
			return
		}
	}
	f.Rules = append(f.Rules, fakeRule{Prefix: prefix, Out: out, Err: err})
}

// Count returns how many recorded calls start with prefix. Safe for concurrent use.
func (f *FakeRunner) Count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}
