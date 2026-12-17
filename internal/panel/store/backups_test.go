package store

import (
	"errors"
	"testing"
	"time"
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
