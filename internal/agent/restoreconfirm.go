package agent

import (
	"context"
	"errors"
	"sync"
	"time"

	"litehost/internal/protocol"
)

const (
	// restoreConfirmWait bounds how long restore.confirm waits for the restore's outcome.
	restoreConfirmWait = 10 * time.Minute
	// restoreArriveWait bounds how long restore.confirm waits for a restore tunnel that has
	// not started yet (the panel confirms right after sending the zip, so it is normally there).
	restoreArriveWait = time.Minute
	// restoreResultTTL is how long an outcome is kept for a repeated confirm.
	restoreResultTTL = 15 * time.Minute
)

var (
	errRestoreMissing = errors.New("A restauração não chegou a esta máquina.")
	errRestoreTimeout = errors.New("A restauração ainda está em andamento nesta máquina; tempo esgotado.")
)

// restoreResult is the outcome of one restore tunnel: done is closed once the restore has
// handed off to install/start (err nil) or failed before that (err set).
type restoreResult struct {
	botID string
	done  chan struct{}
	err   error
	ended time.Time
}

// restoreTracker keeps the outcome of the restore tunnels by tunnel id, for restore.confirm.
// The zero value is ready to use.
type restoreTracker struct {
	mu      sync.Mutex
	m       map[string]*restoreResult
	changed chan struct{} // closed (and replaced) whenever a restore starts

	wait, arrive time.Duration // test hooks; default restoreConfirmWait / restoreArriveWait
}

// start records a restore tunnel that began; finish (idempotent; the first call wins) records
// its outcome.
func (t *restoreTracker) start(tunnelID, botID string) (finish func(error)) {
	r := &restoreResult{botID: botID, done: make(chan struct{})}
	t.mu.Lock()
	if t.m == nil {
		t.m = map[string]*restoreResult{}
	}
	now := time.Now()
	for id, old := range t.m { // forget outcomes nobody asked for
		if !old.ended.IsZero() && now.Sub(old.ended) > restoreResultTTL {
			delete(t.m, id)
		}
	}
	t.m[tunnelID] = r
	if t.changed != nil {
		close(t.changed)
		t.changed = nil
	}
	t.mu.Unlock()
	var once sync.Once
	return func(err error) {
		once.Do(func() {
			t.mu.Lock()
			r.err, r.ended = err, time.Now()
			t.mu.Unlock()
			close(r.done)
		})
	}
}

// confirm waits for the outcome of the restore tunnel tunnelID of botID: nil once it handed
// off to install/start, its error if it failed before. A restore that does not start within
// the arrive wait, or belongs to another bot, gives errRestoreMissing.
func (t *restoreTracker) confirm(ctx context.Context, botID, tunnelID string) error {
	wait, arrive := t.wait, t.arrive
	if wait <= 0 {
		wait = restoreConfirmWait
	}
	if arrive <= 0 {
		arrive = restoreArriveWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	arrived := time.NewTimer(arrive)
	defer arrived.Stop()
	for {
		t.mu.Lock()
		r := t.m[tunnelID]
		if t.changed == nil {
			t.changed = make(chan struct{})
		}
		changed := t.changed
		t.mu.Unlock()
		if r != nil {
			if r.botID != botID {
				return errRestoreMissing
			}
			select {
			case <-r.done:
			case <-ctx.Done():
				return errRestoreTimeout
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			return r.err
		}
		select {
		case <-changed:
		case <-arrived.C:
			return errRestoreMissing
		case <-ctx.Done():
			return errRestoreMissing
		}
	}
}

// handleRestoreConfirm serves restore.confirm.
func (c *Client) handleRestoreConfirm(ctx context.Context, env protocol.Envelope) (any, error) {
	var req protocol.RestoreConfirmReq
	if env.Decode(&req) != nil || !protocol.ValidBotID(req.BotID) || !protocol.ValidTunnelID(req.TunnelID) {
		return nil, errBadRequest
	}
	return struct{}{}, c.restores.confirm(ctx, req.BotID, req.TunnelID)
}
