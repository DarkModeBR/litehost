package jobs

import (
	"context"
	"testing"
	"time"
)

func TestTryLockIsPerBot(t *testing.T) {
	j := New()
	unlock, ok := j.TryLock("bot1", "deploy")
	if !ok || !j.Busy("bot1") || j.Running("bot1") != "deploy" {
		t.Fatal("lock not taken")
	}
	if _, ok := j.TryLock("bot1", "backup"); ok {
		t.Fatal("second lock on the same bot")
	}
	if u2, ok := j.TryLock("bot2", "backup"); !ok {
		t.Fatal("other bot blocked")
	} else {
		u2()
	}
	unlock()
	unlock() // idempotent
	if j.Busy("bot1") {
		t.Fatal("still busy")
	}
	if u3, ok := j.TryLock("bot1", "backup"); !ok {
		t.Fatal("not released")
	} else {
		u3()
	}
}

func TestHeavyLimits(t *testing.T) {
	j := New()
	ctx := context.Background()
	r1, err := j.Heavy(ctx, "n1")
	if err != nil {
		t.Fatal(err)
	}
	// Same node queues behind the first.
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := j.Heavy(short, "n1"); err == nil {
		t.Fatal("second heavy on the same node ran")
	}
	r2, err := j.Heavy(ctx, "n2")
	if err != nil {
		t.Fatal(err)
	}
	// Two in flight panel-wide: a third node waits.
	short2, cancel2 := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel2()
	if _, err := j.Heavy(short2, "n3"); err == nil {
		t.Fatal("third heavy ran")
	}
	got := make(chan func(), 1)
	go func() {
		r, err := j.Heavy(ctx, "n3")
		if err == nil {
			got <- r
		}
	}()
	time.Sleep(30 * time.Millisecond)
	r1()
	r1() // idempotent
	select {
	case r3 := <-got:
		r3()
	case <-time.After(2 * time.Second):
		t.Fatal("queued heavy never started")
	}
	r2()
	// Everything released: the cancelled attempts left no slot behind.
	for _, n := range []string{"n1", "n2", "n3"} {
		r, err := j.Heavy(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		r()
	}
}
