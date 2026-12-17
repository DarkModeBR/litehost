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
