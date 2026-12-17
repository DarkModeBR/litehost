package backups

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"litehost/internal/panel/store"
)

// catchUpAge: at start, a bot whose newest successful auto backup is older than this (or
// that has none) is backed up right away (the panel was probably down at the hour).
const catchUpAge = 26 * time.Hour

// startDelay gives the agents time to reconnect after the panel starts before catching up
// (otherwise every bot's machine would still look offline).
const startDelay = 2 * time.Minute

// Scheduler runs the daily automatic backups: every day at Hour:00 (panel's local time), one
// bot at a time.
type Scheduler struct {
	Svc  *Service
	Hour int // 0–23; the daily backups start at Hour:00

	// AfterBots, if set, runs after each daily round of bot backups (the panel's own backup).
	AfterBots func(ctx context.Context)
	// AfterCatchUp, if set, runs after the catch-up at start (the panel's own backup, which
	// decides by itself whether it is due).
	AfterCatchUp func(ctx context.Context)

	// test hooks
	run  func(ctx context.Context, botID, kind string) (store.Backup, error)
	wait func(ctx context.Context, d time.Duration) bool
}

// NextRun returns the first hour:00 (in now's location) strictly after now.
func NextRun(now time.Time, hour int) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	if !t.After(now) {
		t = time.Date(now.Year(), now.Month(), now.Day()+1, hour, 0, 0, 0, now.Location())
	}
	return t
}

func (sc *Scheduler) hour() int {
	if sc.Hour < 0 || sc.Hour > 23 {
		return 4
	}
	return sc.Hour
}

// runHook runs a scheduler hook (the panel's own backup), recovering a panic so it can't
// take the scheduler's goroutine, and the panel with it, down.
func runHook(ctx context.Context, name string, fn func(context.Context)) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico em tarefa agendada", "hook", name, "panic", fmt.Sprint(r))
		}
	}()
	fn(ctx)
}

// runOne backs up one bot. A panic is recovered and logged, so one bad bot can't take the
// panel down (and crash-loop it through the catch-up at every start).
func (sc *Scheduler) runOne(ctx context.Context, botID string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no backup automático", "bot", botID, "panic", fmt.Sprint(r))
			err = fmt.Errorf("erro interno: %v", r)
		}
	}()
	if sc.run != nil {
		_, err = sc.run(ctx, botID, store.BackupAuto)
		return err
	}
	_, err = sc.Svc.Run(ctx, botID, store.BackupAuto)
	return err
}

func (sc *Scheduler) sleep(ctx context.Context, d time.Duration) bool {
	if sc.wait != nil {
		return sc.wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Loop waits 2 minutes for the agents to reconnect, catches up on missed backups, then runs a
// round every day at Hour:00 until ctx ends.
func (sc *Scheduler) Loop(ctx context.Context) {
	if !sc.sleep(ctx, startDelay) {
		return
	}
	sc.CatchUp(ctx)
	for ctx.Err() == nil {
		now := sc.Svc.now()
		if !sc.sleep(ctx, NextRun(now, sc.hour()).Sub(now)) {
			return
		}
		sc.Round(ctx, nil)
	}
}

// CatchUp backs up, at once, the bots whose newest successful auto backup is older than
// 26 h (or that have none), then runs AfterCatchUp.
func (sc *Scheduler) CatchUp(ctx context.Context) {
	stale, err := sc.staleBots()
	if err != nil {
		slog.Error("falha ao verificar backups atrasados", "error", err.Error())
	} else if len(stale) > 0 {
		slog.Info("fazendo backups atrasados", "bots", len(stale))
		sc.round(ctx, stale, false)
	}
	if sc.AfterCatchUp != nil && ctx.Err() == nil {
		runHook(ctx, "AfterCatchUp", sc.AfterCatchUp)
	}
}

func (sc *Scheduler) staleBots() ([]string, error) {
	bots, err := sc.Svc.St.ListBots()
	if err != nil {
		return nil, err
	}
	now := sc.Svc.now()
	var out []string
	old := map[string]int{} // node → bots skipped: its agent is too old for backups
	for _, b := range bots {
		if sc.Svc.tooOld(b.NodeID) {
			old[b.NodeID]++
			continue
		}
		list, err := sc.Svc.St.ListBackups(b.ID)
		if err != nil {
			return nil, err
		}
		var newest time.Time
		for _, bk := range list { // newest first
			if bk.Kind == store.BackupAuto && bk.Status == store.BackupOK {
				newest = bk.CreatedAt
				break
			}
		}
		if newest.IsZero() || now.Sub(newest) > catchUpAge {
			out = append(out, b.ID)
		}
	}
	for nodeID, n := range old {
		slog.Warn("agente desta máquina é antigo demais para backups; atualize-o (backups atrasados dos bots dela ficam para depois)",
			"node", nodeID, "bots", n)
	}
	return out, nil
}

// Round backs up the given bots (nil = every bot) one at a time. A bot busy with another job
// is retried once after the others. AfterBots runs at the end.
func (sc *Scheduler) Round(ctx context.Context, botIDs []string) { sc.round(ctx, botIDs, true) }

func (sc *Scheduler) round(ctx context.Context, botIDs []string, after bool) {
	if botIDs == nil {
		bots, err := sc.Svc.St.ListBots()
		if err != nil {
			slog.Error("falha ao listar bots para o backup", "error", err.Error())
			return
		}
		for _, b := range bots {
			botIDs = append(botIDs, b.ID)
		}
	}
	var busy []string
	for _, id := range botIDs {
		if ctx.Err() != nil {
			return
		}
		err := sc.runOne(ctx, id)
		switch {
		case errors.Is(err, ErrBusy):
			busy = append(busy, id)
		case errors.Is(err, store.ErrNotFound): // deleted meanwhile
		case err != nil:
			slog.Warn("backup automático falhou", "bot", id, "error", err.Error())
		}
	}
	for _, id := range busy {
		if ctx.Err() != nil {
			return
		}
		if err := sc.runOne(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("backup automático falhou", "bot", id, "error", err.Error())
		}
	}
	if after && sc.AfterBots != nil && ctx.Err() == nil {
		runHook(ctx, "AfterBots", sc.AfterBots)
	}
}
