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
	nodes map[string]chan struct{}
	total chan struct{}
}

// New returns an empty Jobs.
func New() *Jobs {
	return &Jobs{busy: map[string]string{}, nodes: map[string]chan struct{}{}, total: make(chan struct{}, maxHeavyTotal)}
}

// TryLock reserves the bot for job. ok is false when another job already holds it; otherwise
// unlock (idempotent) must be called when the job ends.
func (j *Jobs) TryLock(botID, job string) (unlock func(), ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, held := j.busy[botID]; held {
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
