package store

import (
	"slices"
	"testing"
	"time"
)

func TestTombstones(t *testing.T) {
	s, _, _ := newStore(t)
	n1, err := s.CreateNode("vps1", "h1", false)
	if err != nil {
		t.Fatal(err)
	}
	n2, err := s.CreateNode("vps2", "h2", false)
	if err != nil {
		t.Fatal(err)
	}
	for i, add := range [][2]string{{"bot00001", n1.ID}, {"bot00002", n1.ID}, {"bot00001", n1.ID}, {"bot00001", n2.ID}} {
		added, err := s.AddTombstone(add[0], add[1])
		if err != nil {
			t.Fatal(err)
		}
		if added != (i != 2) { // twice is a no-op
			t.Fatalf("%v added %v", add, added)
		}
	}
	got, err := s.ListTombstones(n1.ID)
	if err != nil || !slices.Equal(got, []string{"bot00001", "bot00002"}) {
		t.Fatalf("%v %v", got, err)
	}
	if err := s.DeleteTombstone("bot00001", n1.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTombstone("bot00009", n1.ID); err != nil { // missing: no-op
		t.Fatal(err)
	}
	if got, _ := s.ListTombstones(n1.ID); !slices.Equal(got, []string{"bot00002"}) {
		t.Fatalf("after delete: %v", got)
	}
	if got, _ := s.ListTombstones(n2.ID); !slices.Equal(got, []string{"bot00001"}) {
		t.Fatalf("other node: %v", got)
	}
	// Removing a machine forgets what waited for it.
	if err := s.DeleteNode(n2.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListTombstones(n2.ID); len(got) != 0 {
		t.Fatalf("removed node: %v", got)
	}
}

func TestMarkCodeRestored(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	now := time.Now()
	for i, id := range []string{"v1", "v2"} {
		if _, err := s.AddVersion(Version{ID: id, BotID: b.ID, CreatedAt: now.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := s.CodeRestoredAt(b.ID); ok || err != nil {
		t.Fatalf("marked before any restore: %v %v", ok, err)
	}
	at := now.Add(-time.Hour)
	if err := s.MarkCodeRestored(b.ID, at); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.CodeRestoredAt(b.ID); !ok || err != nil || got.Unix() != at.Unix() {
		t.Fatalf("%v %v %v", got, ok, err)
	}
	if _, err := s.CurrentVersion(b.ID); err != ErrNotFound {
		t.Fatalf("a version is still current: %v", err)
	}
	// A rollback makes a version current again and drops the mark.
	if err := s.SetCurrentVersion(b.ID, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.CodeRestoredAt(b.ID); ok {
		t.Fatal("mark kept after a rollback")
	}
	// So does a new upload.
	if err := s.MarkCodeRestored(b.ID, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVersion(Version{ID: "v3", BotID: b.ID, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.CodeRestoredAt(b.ID); ok {
		t.Fatal("mark kept after an upload")
	}
	if v, err := s.CurrentVersion(b.ID); err != nil || v.ID != "v3" {
		t.Fatalf("%+v %v", v, err)
	}
	// Deleting the bot removes its mark.
	if err := s.MarkCodeRestored(b.ID, at); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBot(b.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM bot_code_restores`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
}
