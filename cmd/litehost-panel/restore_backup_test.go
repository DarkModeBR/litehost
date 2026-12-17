package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/panelbackup"
	"litehost/internal/panel/store"
)

// backupOf sets up a panel in a new dir and returns a backup zip of it.
func backupOf(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	if _, _, err := runCmd(t, "senha-de-teste-123\n", "setup", "--domain", "x.duckdns.org", "--data", src); err != nil {
		t.Fatal(err)
	}
	st := testStore(t, src)
	zp := filepath.Join(t.TempDir(), "painel.zip")
	f, err := os.Create(zp)
	if err != nil {
		t.Fatal(err)
	}
	if err := panelbackup.Snapshot(context.Background(), st.DB(), src, f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	st.Close()
	return zp
}

func TestRestoreBackupCommand(t *testing.T) {
	zp := backupOf(t)
	dst := filepath.Join(t.TempDir(), "litehost", "panel")

	if _, _, err := runCmd(t, "", "restore-backup", "--data", dst); err == nil || !strings.Contains(err.Error(), "restore-backup") {
		t.Fatalf("no zip: %v", err)
	}
	if _, _, err := runCmd(t, "", "restore-backup", "--data", dst, filepath.Join(t.TempDir(), "nada.zip")); err == nil {
		t.Fatal("missing zip accepted")
	}

	out, errOut, err := runCmd(t, "", "restore-backup", "--data", dst, zp)
	if err != nil {
		t.Fatal(err)
	}
	if out != "x.duckdns.org\n" || !strings.Contains(errOut, "restaurado") {
		t.Fatalf("stdout %q stderr %q", out, errOut)
	}
	st := testStore(t, dst)
	if d, _ := st.GetSetting("domain"); d != "x.duckdns.org" {
		t.Fatalf("domain %q", d)
	}
	h, _ := st.GetSetting("admin_hash")
	if !auth.VerifyPassword(h, "senha-de-teste-123") {
		t.Fatal("password not restored")
	}
	st.Close()

	// A second restore refuses without --force; --force (also after the zip) keeps the files.
	if _, _, err := runCmd(t, "", "restore-backup", "--data", dst, zp); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("second restore: %v", err)
	}
	if _, _, err := runCmd(t, "", "restore-backup", zp, "--force", "--data", dst); err != nil {
		t.Fatal(err)
	}
	if kept, _ := filepath.Glob(filepath.Join(dst, "panel.db.antes-restauracao-*")); len(kept) != 1 {
		t.Fatalf("kept %v", kept)
	}
}

func TestRestoreBackupCheck(t *testing.T) {
	zp := backupOf(t)
	dst := filepath.Join(t.TempDir(), "panel")
	out, errOut, err := runCmd(t, "", "restore-backup", "--check", zp, "--data", dst)
	if err != nil || out != "x.duckdns.org\n" || !strings.Contains(errOut, "íntegro") {
		t.Fatalf("check: %q %q %v", out, errOut, err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("--check touched the data dir: %v", err)
	}
	b, _ := os.ReadFile(zp)
	cut := filepath.Join(t.TempDir(), "cortado.zip")
	os.WriteFile(cut, b[:len(b)-100], 0o600)
	if _, _, err := runCmd(t, "", "restore-backup", "--check", cut); err == nil {
		t.Fatal("cut zip passed --check")
	}
}

// A restore stopped in the middle of its swap is undone by the next restore-backup (and by
// serve, through the same panelbackup.Recover).
func TestRestoreBackupRepairsInterruptedRestore(t *testing.T) {
	zp := backupOf(t)
	dst := filepath.Join(t.TempDir(), "panel")
	if _, _, err := runCmd(t, "", "restore-backup", "--data", dst, zp); err != nil {
		t.Fatal(err)
	}
	// What a crash after moving the old database aside leaves: no panel.db, a journal.
	aside := "panel.db.antes-restauracao-20261217-101010"
	if err := os.Rename(filepath.Join(dst, "panel.db"), filepath.Join(dst, aside)); err != nil {
		t.Fatal(err)
	}
	j := `{"staging":".restore-1","aside":{"panel.db":"` + aside + `","panel.db-wal":"","panel.db-shm":"","panel.db-journal":"","secret.key":"","acme":""}}`
	if err := os.WriteFile(filepath.Join(dst, ".restauracao-em-andamento.json"), []byte(j), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := runCmd(t, "", "restore-backup", "--force", "--data", dst, zp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "interrompida") {
		t.Fatalf("stderr %q", errOut)
	}
	if _, err := os.Stat(filepath.Join(dst, "panel.db")); err != nil {
		t.Fatal(err)
	}
	// An incomplete journal is refused: nothing undone, nothing restored.
	if err := os.WriteFile(filepath.Join(dst, ".restauracao-em-andamento.json"), []byte(`{"aside":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCmd(t, "", "restore-backup", "--force", "--data", dst, zp); err == nil || !strings.Contains(err.Error(), "incompleto") {
		t.Fatalf("incomplete journal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "panel.db")); err != nil {
		t.Fatalf("panel.db touched: %v", err)
	}
}

func TestRestoreBackupRefusesRunningPanel(t *testing.T) {
	zp := backupOf(t)
	dst := filepath.Join(t.TempDir(), "panel")
	old := panelActive
	panelActive = func() bool { return true }
	defer func() { panelActive = old }()
	_, _, err := runCmd(t, "", "restore-backup", "--data", dst, zp)
	if err == nil || !strings.Contains(err.Error(), "systemctl stop litehost-panel") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "panel.db")); err == nil {
		t.Fatal("restored while the panel runs")
	}
}

func TestDataLockExcludesRestore(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("o lock da pasta de dados usa flock (Linux)")
	}
	zp := backupOf(t)
	dst := filepath.Join(t.TempDir(), "panel")
	if err := ensureDataDir(dst); err != nil {
		t.Fatal(err)
	}
	release, err := lockData(dst) // a panel serving from dst
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCmd(t, "", "restore-backup", "--data", dst, zp); err == nil || !strings.Contains(err.Error(), "usando") {
		t.Fatalf("err %v", err)
	}
	if _, err := lockData(dst); err == nil {
		t.Fatal("second lock taken")
	}
	release()
	if _, _, err := runCmd(t, "", "restore-backup", "--data", dst, zp); err != nil {
		t.Fatal(err)
	}
}

// After a restore on a new machine, the panel's own machine keeps its id, name and bots but
// gets a new agent token; without a local machine one is created.
func TestAddNodeReuseLocal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if _, _, err := runCmd(t, "senha-de-teste-123\n", "setup", "--domain", "x.duckdns.org", "--data", dir); err != nil {
		t.Fatal(err)
	}
	out1, _, err := runCmd(t, "", "add-node", "--name", "principal", "--local", "--reuse-local", "--data", dir)
	if err != nil {
		t.Fatal(err)
	}
	out2, _, err := runCmd(t, "", "add-node", "--name", "outro-nome", "--local", "--reuse-local", "--data", dir)
	if err != nil {
		t.Fatal(err)
	}
	tok1, tok2 := strings.TrimSpace(out1), strings.TrimSpace(out2)
	if len(tok2) != 43 || tok1 == tok2 {
		t.Fatalf("tokens %q %q", tok1, tok2)
	}
	st := testStore(t, dir)
	nodes, _ := st.ListNodes()
	if len(nodes) != 1 || !nodes[0].IsLocal || nodes[0].Name != "principal" {
		t.Fatalf("nodes %+v", nodes)
	}
	if n, err := st.NodeByTokenHash(auth.HashToken(tok2)); err != nil || n.ID != nodes[0].ID {
		t.Fatalf("new token: %+v %v", n, err)
	}
	if _, err := st.NodeByTokenHash(auth.HashToken(tok1)); err == nil {
		t.Fatal("old token still valid")
	}
	if _, _, err := runCmd(t, "", "add-node", "--name", "x", "--reuse-local", "--data", dir); err == nil {
		t.Fatal("--reuse-local without --local accepted")
	}
}

// --reuse-local is for a panel machine reinstalled from scratch: the backups it held went with
// its old disk, so their records go (a restore from them could only fail); backups held by
// other machines stay.
func TestAddNodeReuseLocalDropsItsBackups(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if _, _, err := runCmd(t, "senha-de-teste-123\n", "setup", "--domain", "x.duckdns.org", "--data", dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCmd(t, "", "add-node", "--name", "principal", "--local", "--data", dir); err != nil {
		t.Fatal(err)
	}
	st := testStore(t, dir)
	nodes, _ := st.ListNodes()
	local := nodes[0]
	other, err := st.CreateNode("outra", "hash-outra", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateBot(store.Bot{ID: "bot00001", Name: "b", NodeID: other.ID, Language: "node", Entry: "index.js", MemoryMB: 128}); err != nil {
		t.Fatal(err)
	}
	for _, b := range []store.Backup{
		{ID: "0000000000000001", BotID: "bot00001", NodeID: local.ID, Kind: store.BackupAuto, Status: store.BackupOK},
		{ID: "0000000000000002", BotID: "bot00001", NodeID: other.ID, Kind: store.BackupAuto, Status: store.BackupOK},
	} {
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AddTombstone("bot00002", local.ID); err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, errOut, err := runCmd(t, "", "add-node", "--name", "principal", "--local", "--reuse-local", "--data", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "1 backup") {
		t.Fatalf("stderr %q", errOut)
	}
	st = testStore(t, dir)
	defer st.Close()
	if _, err := st.GetBackup("0000000000000001"); err == nil {
		t.Fatal("record of a backup held on the reinstalled machine kept")
	}
	if _, err := st.GetBackup("0000000000000002"); err != nil {
		t.Fatalf("backup held elsewhere dropped: %v", err)
	}
	if ids, _ := st.ListTombstones(local.ID); len(ids) != 0 {
		t.Fatalf("tombstones %v", ids)
	}
}
