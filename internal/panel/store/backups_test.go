package store

import (
	"errors"
	"testing"
	"time"

	"litehost/internal/protocol"
)

func TestBackupRecords(t *testing.T) {
	s, _, _ := newStore(t)
	n, b := mkBot(t, s)
	at := time.Unix(1_800_000_000, 0)
	mk := func(id, kind string, sec int64) Backup {
		t.Helper()
		bk := Backup{ID: id, BotID: b.ID, NodeID: n.ID, Kind: kind, VersionID: "v1", SameAccount: true, CreatedAt: at.Add(time.Duration(sec) * time.Second)}
		if err := s.CreateBackup(bk); err != nil {
			t.Fatal(err)
		}
		return bk
	}
	mk("0000000000000001", BackupAuto, 0)
	mk("0000000000000002", BackupManual, 10)
	got, err := s.GetBackup("0000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != BackupRunning || got.Kind != BackupAuto || got.VersionID != "v1" || !got.SameAccount ||
		got.Size != 0 || !got.CreatedAt.Equal(at) || got.NodeID != n.ID || got.BotID != b.ID {
		t.Fatalf("%+v", got)
	}
	if err := s.FinishBackup("0000000000000001", 1234, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBackup("0000000000000002", 99, "sem espaço"); err != nil {
		t.Fatal(err)
	}
	// Finishing twice does nothing: only a running backup can finish.
	if err := s.FinishBackup("0000000000000001", 1, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second finish: %v", err)
	}
	list, err := s.ListBackups(b.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("%v %+v", err, list)
	}
	if list[0].ID != "0000000000000002" || list[0].Status != BackupFailed || list[0].Error != "sem espaço" || list[0].Size != 0 {
		t.Fatalf("newest: %+v", list[0])
	}
	if list[1].Status != BackupOK || list[1].Size != 1234 || list[1].Error != "" {
		t.Fatalf("oldest: %+v", list[1])
	}
	if err := s.MarkBackupDeleting("0000000000000001"); err != nil {
		t.Fatal(err)
	}
	on, err := s.ListBackupsOnNode(n.ID)
	if err != nil || len(on) != 2 {
		t.Fatalf("%v %+v", err, on)
	}
	if g, _ := s.GetBackup("0000000000000001"); g.Status != BackupDeleting {
		t.Fatalf("%+v", g)
	}
	if err := s.DeleteBackupRecord("0000000000000001"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetBackup("0000000000000001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if err := s.DeleteBackupRecord("0000000000000001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if list, _ := s.ListBackups("zzzzzzzz"); len(list) != 0 {
		t.Fatalf("other bot: %+v", list)
	}
}

func TestFailRunningBackups(t *testing.T) {
	s, _, _ := newStore(t)
	n, b := mkBot(t, s)
	for _, id := range []string{"0000000000000001", "0000000000000002"} {
		if err := s.CreateBackup(Backup{ID: id, BotID: b.ID, NodeID: n.ID, Kind: BackupAuto}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishBackup("0000000000000002", 10, ""); err != nil {
		t.Fatal(err)
	}
	if k, err := s.FailRunningBackups(); err != nil || k != 1 {
		t.Fatalf("%d %v", k, err)
	}
	g, _ := s.GetBackup("0000000000000001")
	if g.Status != BackupFailed || g.Error != "Interrompido: o painel reiniciou." {
		t.Fatalf("%+v", g)
	}
	if g, _ := s.GetBackup("0000000000000002"); g.Status != BackupOK {
		t.Fatalf("%+v", g)
	}
}

func TestCreateBackupWithStatus(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	if err := s.CreateBackup(Backup{ID: "0000000000000003", BotID: b.ID, Kind: BackupAuto, Status: BackupFailed, Error: "A máquina do bot está offline."}); err != nil {
		t.Fatal(err)
	}
	g, err := s.GetBackup("0000000000000003")
	if err != nil || g.Status != BackupFailed || g.NodeID != "" || g.Error == "" || g.CreatedAt.IsZero() {
		t.Fatalf("%v %+v", err, g)
	}
}

func TestDeleteNodeDropsItsBackupRecords(t *testing.T) {
	s, _, _ := newStore(t)
	n, b := mkBot(t, s)
	holder, err := s.CreateNode("vps2", "hash2", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBackup(Backup{ID: "0000000000000001", BotID: b.ID, NodeID: holder.ID, Kind: BackupAuto}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBackup(Backup{ID: "0000000000000002", BotID: b.ID, NodeID: n.ID, Kind: BackupAuto}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(holder.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListBackups(b.ID)
	if len(list) != 1 || list[0].ID != "0000000000000002" {
		t.Fatalf("%+v", list)
	}
}

// RemoveNode with a bot left retires the machine: hidden, token revoked, the copies it held
// and its tombstones forgotten; the row goes when its last bot leaves (moved or deleted).
func TestRemoveNodeRetiresUntilLastBotLeaves(t *testing.T) {
	s, _, _ := newStore(t)
	dead, b := mkBot(t, s)
	if err := s.CreateBot(Bot{ID: "efgh5678", Name: "outro", NodeID: dead.ID, Language: protocol.LangNode, Entry: "index.js", MemoryMB: 128}); err != nil {
		t.Fatal(err)
	}
	holder, err := s.CreateNode("vps2", "hash2", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, bk := range []Backup{
		{ID: "0000000000000001", BotID: b.ID, NodeID: holder.ID, Kind: BackupAuto, Status: BackupOK},
		{ID: "0000000000000002", BotID: holder.ID, NodeID: dead.ID, Kind: BackupAuto, Status: BackupOK}, // held on the dead one
		{ID: "0000000000000003", BotID: "efgh5678", NodeID: holder.ID, Kind: BackupAuto, Status: BackupFailed},
	} {
		if err := s.CreateBackup(bk); err != nil {
			t.Fatal(err)
		}
	}
	if counts, err := s.BackedUpBots(); err != nil || counts[dead.ID] != 1 || len(counts) != 1 {
		t.Fatalf("%v %v", counts, err)
	}
	if ok, _ := s.HasBackupElsewhere(b.ID, dead.ID); !ok {
		t.Fatal("abcd1234 has a backup elsewhere")
	}
	if ok, _ := s.HasBackupElsewhere("efgh5678", dead.ID); ok {
		t.Fatal("a failed backup counted")
	}
	if _, err := s.AddTombstone("zzzz9999", dead.ID); err != nil {
		t.Fatal(err)
	}
	retired, err := s.RemoveNode(dead.ID)
	if err != nil || !retired {
		t.Fatalf("%v %v", retired, err)
	}
	if nodes, _ := s.ListNodes(); len(nodes) != 1 || nodes[0].ID != holder.ID {
		t.Fatalf("listed %+v", nodes)
	}
	if _, err := s.NodeByTokenHash("hash1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("token of the removed machine still valid")
	}
	if _, err := s.UpdateNodeMeta(dead.ID, NodeMeta{Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("removed machine editable")
	}
	if _, err := s.GetBackup("0000000000000002"); !errors.Is(err, ErrNotFound) {
		t.Fatal("copy held on the removed machine kept")
	}
	if ids, _ := s.ListTombstones(dead.ID); len(ids) != 0 {
		t.Fatalf("tombstones %v", ids)
	}
	if _, err := s.RemoveNode(dead.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	// One bot is restored elsewhere, the other deleted: the row goes with the last one.
	if err := s.SetBotNode(b.ID, holder.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	if ids, _ := s.ListTombstones(dead.ID); len(ids) != 0 {
		t.Fatalf("tombstone on a removed machine: %v", ids)
	}
	if err := s.UpdateNodeInfo(dead.ID, protocol.Hello{}, time.Now()); err != nil {
		t.Fatal("row dropped while a bot still refers to it")
	}
	if err := s.DeleteBot("efgh5678"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateNodeInfo(dead.ID, protocol.Hello{}, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("row kept: %v", err)
	}
	// Without bots RemoveNode deletes the row at once.
	other, err := s.CreateNode("vps3", "hash3", false)
	if err != nil {
		t.Fatal(err)
	}
	if retired, err := s.RemoveNode(other.ID); err != nil || retired {
		t.Fatalf("%v %v", retired, err)
	}
	if err := s.UpdateNodeInfo(other.ID, protocol.Hello{}, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("row kept: %v", err)
	}
}
