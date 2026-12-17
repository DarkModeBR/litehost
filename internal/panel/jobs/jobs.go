// Package jobs serialises the long operations on a bot (deploy/update, backup, restore, move,
// rollback) and limits the heavy file transfers between machines.
package jobs

import (
	"context"
	"sync"
)

const (
	maxHeavyPerNode = 1
	maxHeavyTotal   = 2
)

// Jobs holds the per-bot job lock and the heavy-transfer limits.
type Jobs struct {
	mu    sync.Mutex
	busy  map[string]string // botID → job name
	quick map[string]int    // botID → quick commands in flight (TryQuick)
	nodes map[string]chan struct{}
	total chan struct{}
}

// New returns an empty Jobs.
func New() *Jobs {
	return &Jobs{busy: map[string]string{}, quick: map[string]int{}, nodes: map[string]chan struct{}{}, total: make(chan struct{}, maxHeavyTotal)}
}

// relocating reports whether job changes the bot's machine or files from under the quick
// commands (TryQuick): a restore or a move.
func relocating(job string) bool { return job == "restore" || job == "move" }

// TryLock reserves the bot for job. ok is false when another job already holds it (or, for a
// restore or move, while a quick command is in flight); otherwise unlock (idempotent) must be
// called when the job ends.
func (j *Jobs) TryLock(botID, job string) (unlock func(), ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, held := j.busy[botID]; held {
		return nil, false
	}
	if relocating(job) && j.quick[botID] > 0 {
		return nil, false
	}
	j.busy[botID] = job
	var once sync.Once
	return func() {
		once.Do(func() {
			j.mu.Lock()
			delete(j.busy, botID)
			j.mu.Unlock()
		})
	}, true
}

// TryQuick reserves the bot for a quick command sent to its machine (start, stop, settings,
// env). It runs beside any job but a restore or a move: while one of those holds the bot, ok
// is false; until unlock (idempotent) is called, neither can start. Quick commands do not
// exclude each other.
func (j *Jobs) TryQuick(botID string) (unlock func(), ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if relocating(j.busy[botID]) {
		return nil, false
	}
	j.quick[botID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			j.mu.Lock()
			if j.quick[botID]--; j.quick[botID] <= 0 {
				delete(j.quick, botID)
			}
			j.mu.Unlock()
		})
	}, true
}

// Busy reports whether a job holds the bot.
func (j *Jobs) Busy(botID string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, held := j.busy[botID]
	return held
}

// Running returns the name of the job holding the bot ("" if none).
func (j *Jobs) Running(botID string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.busy[botID]
}

func (j *Jobs) nodeSem(nodeID string) chan struct{} {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.nodes[nodeID]
	if !ok {
		c = make(chan struct{}, maxHeavyPerNode)
		j.nodes[nodeID] = c
	}
	return c
}

// Heavy waits (queues) for a heavy-transfer slot: at most one per source node and two overall.
// It returns ctx's error if ctx ends first. release (idempotent) frees the slot.
func (j *Jobs) Heavy(ctx context.Context, nodeID string) (release func(), err error) {
	ns := j.nodeSem(nodeID)
	select {
	case ns <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case j.total <- struct{}{}:
	case <-ctx.Done():
		<-ns
		return nil, ctx.Err()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-j.total
			<-ns
		})
	}, nil
}
