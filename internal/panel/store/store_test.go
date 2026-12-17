package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"litehost/internal/panel/secret"
	"litehost/internal/protocol"
)

func newStore(t *testing.T) (*Store, string, *secret.Box) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "panel.db")
	s, err := Open(path, box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path, box
}

func mkBot(t *testing.T, s *Store) (Node, Bot) {
	t.Helper()
	n, err := s.CreateNode("vps1", "hash1", false)
	if err != nil {
		t.Fatal(err)
	}
	b := Bot{ID: "abcd1234", Name: "meubot", NodeID: n.ID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 128, Enabled: true, Status: protocol.StatusStopped}
	if err := s.CreateBot(b); err != nil {
		t.Fatal(err)
	}
	return n, b
}

func TestEnvEncryptedAtRest(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	if got, err := s.GetEnv(b.ID); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty env: %v %v", got, err)
	}
	if err := s.SetEnv(b.ID, map[string]string{"TOKEN": "segredo"}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := s.db.QueryRow(`SELECT value FROM bot_env WHERE bot_id=? AND key='TOKEN'`, b.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "segredo") {
		t.Fatal("stored in plaintext")
	}
	got, err := s.GetEnv(b.ID)
	if err != nil || got["TOKEN"] != "segredo" {
		t.Fatalf("got %v %v", got, err)
	}
	if err := s.SetEnv(b.ID, map[string]string{"OUTRO": "1"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetEnv(b.ID)
	if len(got) != 1 || got["OUTRO"] != "1" {
		t.Fatalf("replace failed: %v", got)
	}
}

func TestBotCRUD(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	bots, err := s.ListBots()
	if err != nil || len(bots) != 1 || bots[0].Name != "meubot" {
		t.Fatalf("%v %v", bots, err)
	}
	if err := s.SetBotStatus(b.ID, protocol.StatusRunning); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetBot(b.ID)
	if g.Status != protocol.StatusRunning || g.CreatedAt.IsZero() {
		t.Fatalf("%+v", g)
	}
	g.Name = "novo"
	g.MemoryMB = 256
	if err := s.UpdateBot(g); err != nil {
		t.Fatal(err)
	}
	g2, _ := s.GetBot(b.ID)
	if g2.Name != "novo" || g2.MemoryMB != 256 {
		t.Fatalf("%+v", g2)
	}
	if err := s.UpdateBot(Bot{ID: "zzzzzzzz"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if err := s.SetBotStatus("zzzzzzzz", protocol.StatusStopped); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.GetBot("zzzzzzzz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	s.SetEnv(b.ID, map[string]string{"A": "b"})
	if err := s.DeleteBot(b.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM bot_env`).Scan(&n)
	if n != 0 {
		t.Fatalf("env rows left: %d", n)
	}
}

func TestNodes(t *testing.T) {
	s, _, _ := newStore(t)
	n, _ := mkBot(t, s)
	if !protocol.ValidBotID(n.ID) {
		t.Fatalf("id %q", n.ID)
	}
	got, err := s.NodeByTokenHash("hash1")
	if err != nil || got.ID != n.ID {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := s.NodeByTokenHash("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	seen := time.Unix(1700000000, 0)
	if err := s.UpdateNodeInfo(n.ID, protocol.Hello{AgentVersion: "1.0", Hostname: "h", TotalMB: 1000, SwapMB: 2000, CPUs: 2}, seen); err != nil {
		t.Fatal(err)
	}
	ns, _ := s.ListNodes()
	if len(ns) != 1 || ns[0].Hostname != "h" || ns[0].CPUs != 2 || !ns[0].LastSeen.Equal(seen) || ns[0].LastSeen.Location() != time.UTC {
		t.Fatalf("%+v", ns)
	}
	if err := s.UpdateNodeInfo("zzzzzzzz", protocol.Hello{}, seen); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestDeleteNodeWithBots(t *testing.T) {
	s, _, _ := newStore(t)
	n, b := mkBot(t, s)
	err := s.DeleteNode(n.ID)
	if err == nil || err.Error() != "Remova os bots desta máquina primeiro." {
		t.Fatalf("got %v", err)
	}
	s.DeleteBot(b.ID)
	if err := s.DeleteNode(n.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(n.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestSessions(t *testing.T) {
	s, _, _ := newStore(t)
	now := time.Now()
	if err := s.CreateSession("t1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.SessionValid("t1", now); !ok {
		t.Fatal("should be valid")
	}
	if ok, _ := s.SessionValid("t1", now.Add(2*time.Hour)); ok {
		t.Fatal("should be expired")
	}
	if ok, _ := s.SessionValid("nope", now); ok {
		t.Fatal("unknown valid")
	}
	s.CreateSession("t2", now.Add(time.Hour))
	if err := s.DeleteSession("t1"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.SessionValid("t1", now); ok {
		t.Fatal("deleted valid")
	}
	if err := s.DeleteAllSessions(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.SessionValid("t2", now); ok {
		t.Fatal("all should be gone")
	}
}

func TestSettings(t *testing.T) {
	s, _, _ := newStore(t)
	if _, err := s.GetSetting("domain"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	s.SetSetting("domain", "a")
	s.SetSetting("domain", "b")
	if v, _ := s.GetSetting("domain"); v != "b" {
		t.Fatalf("got %q", v)
	}
}

func TestReopenKeepsData(t *testing.T) {
	s, path, box := newStore(t)
	_, b := mkBot(t, s)
	s.SetEnv(b.ID, map[string]string{"TOKEN": "x"})
	s.SetSetting("admin_hash", "h")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path, box)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if bots, _ := s2.ListBots(); len(bots) != 1 {
		t.Fatalf("bots %v", bots)
	}
	if e, _ := s2.GetEnv(b.ID); e["TOKEN"] != "x" {
		t.Fatalf("env %v", e)
	}
	if v, _ := s2.GetSetting("admin_hash"); v != "h" {
		t.Fatal("setting")
	}
	var v int
	s2.db.QueryRow(`SELECT COUNT(*) FROM schema_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatalf("schema_version rows %d want %d", v, len(migrations))
	}
}

func TestPragmas(t *testing.T) {
	s, _, _ := newStore(t)
	var jm string
	var fk, bt int
	s.db.QueryRow(`PRAGMA journal_mode`).Scan(&jm)
	s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&bt)
	if jm != "wal" || fk != 1 || bt != 5000 {
		t.Fatalf("pragmas: %s %d %d", jm, fk, bt)
	}
	if err := s.CreateBot(Bot{ID: "abcd1234", NodeID: "nonexist"}); err == nil {
		t.Fatal("FK not enforced")
	}
}

func TestDeleteExpiredSessions(t *testing.T) {
	s, _, _ := newStore(t)
	now := time.Now()
	s.CreateSession("old", now.Add(-time.Hour))
	s.CreateSession("edge", now)
	s.CreateSession("live", now.Add(time.Hour))
	n, err := s.DeleteExpiredSessions(now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("deleted %d, want 2", n)
	}
	if ok, _ := s.SessionValid("live", now); !ok {
		t.Fatal("live session must survive")
	}
	if n, _ := s.DeleteExpiredSessions(now); n != 0 {
		t.Fatalf("second purge deleted %d", n)
	}
}

func TestSetBotEnabledTouchesOnlyEnabled(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	g, _ := s.GetBot(b.ID)
	g.Name = "renomeado"
	if err := s.UpdateBot(g); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBotEnabled(b.ID, !b.Enabled); err != nil {
		t.Fatal(err)
	}
	g2, _ := s.GetBot(b.ID)
	if g2.Enabled == b.Enabled || g2.Name != "renomeado" {
		t.Fatalf("%+v", g2)
	}
	if err := s.SetBotEnabled("zzzzzzzz", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestSetNodeLastSeen(t *testing.T) {
	s, _, _ := newStore(t)
	n, _ := mkBot(t, s)
	at := time.Unix(1700000000, 0)
	if err := s.SetNodeLastSeen(n.ID, at); err != nil {
		t.Fatal(err)
	}
	nodes, _ := s.ListNodes()
	if len(nodes) != 1 || !nodes[0].LastSeen.Equal(at) {
		t.Fatalf("%+v", nodes)
	}
	if err := s.SetNodeLastSeen("zzzzzzzz", at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestNodeMetaDefaultsAndUpdate(t *testing.T) {
	s, _, _ := newStore(t)
	n, _ := mkBot(t, s)
	if n.IP != "" || n.Description != "" || n.Icon != "bi-hdd-rack" || n.Color != "#a3a3a3" {
		t.Fatalf("defaults: %+v", n)
	}
	if n.Account != "" {
		t.Fatalf("account default: %q", n.Account)
	}
	got, err := s.UpdateNodeMeta(n.ID, NodeMeta{Name: "Principal", Description: "VPS de SP", Icon: "bi-cpu", Color: "#ff00aa", Account: "Conta 1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Principal" || got.Description != "VPS de SP" || got.Icon != "bi-cpu" || got.Color != "#ff00aa" || got.ID != n.ID || got.Account != "Conta 1" {
		t.Fatalf("%+v", got)
	}
	ns, _ := s.ListNodes()
	if len(ns) != 1 || ns[0].Name != "Principal" || ns[0].Icon != "bi-cpu" || ns[0].Account != "Conta 1" {
		t.Fatalf("%+v", ns)
	}
	if _, err := s.UpdateNodeMeta("zzzzzzzz", NodeMeta{Name: "x", Icon: "bi-x", Color: "#000000"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestSetNodeIP(t *testing.T) {
	s, _, _ := newStore(t)
	n, _ := mkBot(t, s)
	if err := s.SetNodeIP(n.ID, "203.0.113.7"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.NodeByTokenHash("hash1")
	if got.IP != "203.0.113.7" {
		t.Fatalf("%+v", got)
	}
	if err := s.SetNodeIP("zzzzzzzz", "1.1.1.1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestAddVersionKeepsThree(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	base := time.Now().Add(-time.Hour)
	var dropped []string
	for i, id := range []string{"v1", "v2", "v3", "v4", "v5"} {
		rm, err := s.AddVersion(Version{ID: id, BotID: b.ID, CreatedAt: base.Add(time.Duration(i) * time.Minute), Size: int64(i + 1), FileCount: 2})
		if err != nil {
			t.Fatal(err)
		}
		dropped = append(dropped, rm...)
	}
	if len(dropped) != 2 || dropped[0] != "v1" || dropped[1] != "v2" {
		t.Fatalf("dropped %v", dropped)
	}
	vs, err := s.ListVersions(b.ID)
	if err != nil || len(vs) != 3 || vs[0].ID != "v5" || vs[2].ID != "v3" {
		t.Fatalf("%v %v", vs, err)
	}
	if !vs[0].Current || vs[1].Current || vs[2].Current {
		t.Fatalf("current flags %+v", vs)
	}
	if vs[0].Size != 5 || vs[0].FileCount != 2 {
		t.Fatalf("%+v", vs[0])
	}
	// Versions die with their bot.
	if err := s.DeleteBot(b.ID); err != nil {
		t.Fatal(err)
	}
	if vs, _ := s.ListVersions(b.ID); len(vs) != 0 {
		t.Fatal("versions kept")
	}
}

func TestSetCurrentVersion(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	if _, err := s.CurrentVersion(b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no versions: %v", err)
	}
	now := time.Now()
	for i, id := range []string{"v1", "v2"} {
		if _, err := s.AddVersion(Version{ID: id, BotID: b.ID, CreatedAt: now.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if c, _ := s.CurrentVersion(b.ID); c.ID != "v2" {
		t.Fatalf("%+v", c)
	}
	if err := s.SetCurrentVersion(b.ID, "v1"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.CurrentVersion(b.ID); c.ID != "v1" || !c.Current {
		t.Fatalf("%+v", c)
	}
	if v2, _ := s.GetVersion(b.ID, "v2"); v2.Current {
		t.Fatal("v2 still current")
	}
	if err := s.SetCurrentVersion(b.ID, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	// A new upload after a rollback becomes current again and the oldest goes.
	if _, err := s.AddVersion(Version{ID: "v3", BotID: b.ID, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.CurrentVersion(b.ID); c.ID != "v3" {
		t.Fatalf("%+v", c)
	}
}

func TestSetBotNodeTouchesOnlyNodeAndStatus(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	other, err := s.CreateNode("outra", "hash-outra", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTombstone(b.ID, other.ID); err != nil { // an old copy waited to be deleted there
		t.Fatal(err)
	}
	if err := s.SetBotNode(b.ID, other.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetBot(b.ID)
	if g.NodeID != other.ID || g.Status != protocol.StatusInstalling || g.Name != b.Name || g.MemoryMB != b.MemoryMB || g.Enabled != b.Enabled {
		t.Fatalf("%+v", g)
	}
	if ids, _ := s.ListTombstones(other.ID); len(ids) != 0 {
		t.Fatalf("tombstone of a bot that lives there: %v", ids)
	}
	// The copy left on the old node is tombstoned in the same write.
	if ids, _ := s.ListTombstones(b.NodeID); len(ids) != 1 || ids[0] != b.ID {
		t.Fatalf("old node tombstones: %v", ids)
	}
	if err := s.SetBotNode("zzzzzzzz", other.ID, protocol.StatusInstalling); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}
