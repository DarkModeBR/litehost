package panelbackup

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
)

// panelDir makes a data dir like the panel's: panel.db (with a bot, its sealed env and the
// domain), secret.key and an acme cache.
func panelDir(t *testing.T) (string, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetSetting("domain", "painel.duckdns.org"); err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNode("antiga", "hash", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateBot(store.Bot{ID: "bot00001", Name: "Meu bot", NodeID: n.ID, Language: "node", Entry: "index.js", MemoryMB: 128}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("bot00001", map[string]string{"TOKEN": "segredo"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"acme_account+key": "conta", "painel.duckdns.org": "certificado"} {
		if err := os.WriteFile(filepath.Join(dir, "acme", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, st
}

func snapshotFile(t *testing.T, st *store.Store, dir string) string {
	t.Helper()
	zp := filepath.Join(t.TempDir(), "painel.zip")
	f, err := os.Create(zp)
	if err != nil {
		t.Fatal(err)
	}
	if err := Snapshot(context.Background(), st.DB(), dir, f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zp
}

func zipNames(t *testing.T, zp string) []string {
	t.Helper()
	zr, err := zip.OpenReader(zp)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func TestSnapshotContainsDbKeyAndAcme(t *testing.T) {
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)

	got := strings.Join(zipNames(t, zp), ",")
	for _, want := range []string{"manifest.json", "panel.db", "secret.key", "acme/acme_account+key", "acme/painel.duckdns.org"} {
		if !strings.Contains(","+got+",", ","+want+",") {
			t.Fatalf("zip has %s, missing %s", got, want)
		}
	}
	m, err := ReadManifest(zp)
	if err != nil || m.Version != FormatVersion || m.Domain != "painel.duckdns.org" || m.CreatedAt.IsZero() {
		t.Fatalf("manifest %+v, %v", m, err)
	}
	// No temporary copy of the database is left behind.
	if left, _ := filepath.Glob(filepath.Join(dir, ".snapshot-*")); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}

	// Restored into a new dir, the database opens with the restored key and has the same rows.
	dst := filepath.Join(t.TempDir(), "panel")
	if _, err := Restore(zp, dst, false); err != nil {
		t.Fatal(err)
	}
	box, err := secret.LoadOrCreateKey(filepath.Join(dst, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.Open(filepath.Join(dst, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if d, err := rs.GetSetting("domain"); err != nil || d != "painel.duckdns.org" {
		t.Fatalf("domain %q, %v", d, err)
	}
	b, err := rs.GetBot("bot00001")
	if err != nil || b.Name != "Meu bot" {
		t.Fatalf("bot %+v, %v", b, err)
	}
	env, err := rs.GetEnv("bot00001")
	if err != nil || env["TOKEN"] != "segredo" {
		t.Fatalf("env %v, %v", env, err)
	}
	if body, err := os.ReadFile(filepath.Join(dst, "acme", "painel.duckdns.org")); err != nil || string(body) != "certificado" {
		t.Fatalf("acme %q, %v", body, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dst, ".restore-*")); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{"panel.db", "secret.key", "acme/painel.duckdns.org"} {
			if fi, err := os.Stat(filepath.Join(dst, p)); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v, %v", p, fi.Mode(), err)
			}
		}
		for _, p := range []string{".", "acme"} {
			if fi, err := os.Stat(filepath.Join(dst, p)); err != nil || fi.Mode().Perm() != 0o700 {
				t.Fatalf("%s mode %v, %v", p, fi.Mode(), err)
			}
		}
	}
}

// The snapshot is taken from a live database: rows written after it was taken are not in it,
// rows written before (still in the WAL) are.
func TestSnapshotSeesWALRows(t *testing.T) {
	dir, st := panelDir(t)
	if err := st.SetSetting("marca", "antes"); err != nil {
		t.Fatal(err)
	}
	zp := snapshotFile(t, st, dir)
	if err := st.SetSetting("marca", "depois"); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "panel")
	if _, err := Restore(zp, dst, false); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dst, "panel.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key='marca'`).Scan(&v); err != nil || v != "antes" {
		t.Fatalf("marca %q, %v", v, err)
	}
}

func TestSnapshotFailsWithoutDisk(t *testing.T) {
	dir, st := panelDir(t)
	old := diskFree
	diskFree = func(string) (uint64, error) { return 1024, nil }
	defer func() { diskFree = old }()
	var buf bytes.Buffer
	err := Snapshot(context.Background(), st.DB(), dir, &buf)
	if err == nil || err.Error() != "Espaço em disco insuficiente para copiar o banco do painel." {
		t.Fatalf("err %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("%d bytes written before the failure", buf.Len())
	}
	if err := CheckSpace(dir); err == nil {
		t.Fatal("CheckSpace passed")
	}
}

type failWriter struct{ n int }

func (f *failWriter) Write(p []byte) (int, error) {
	if f.n += len(p); f.n > 4096 {
		return 0, errors.New("conexão caiu")
	}
	return len(p), nil
}

func TestSnapshotWriterFailureRemovesTemp(t *testing.T) {
	dir, st := panelDir(t)
	// Make the database big enough to need several writes.
	big := strings.Repeat("x", 64<<10)
	for i := range 8 {
		if err := st.SetSetting("pad"+string(rune('a'+i)), big); err != nil {
			t.Fatal(err)
		}
	}
	if err := Snapshot(context.Background(), st.DB(), dir, &failWriter{}); err == nil {
		t.Fatal("no error")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".snapshot-*")); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
}

func TestRestoreRefusesExistingWithoutForce(t *testing.T) {
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)

	dst := t.TempDir()
	for name, body := range map[string]string{"panel.db": "antigo", "panel.db-wal": "wal antigo", "secret.key": "chave antiga"} {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Restore(zp, dst, false)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("err %v", err)
	}
	if body, _ := os.ReadFile(filepath.Join(dst, "panel.db")); string(body) != "antigo" {
		t.Fatalf("panel.db changed: %q", body)
	}
	if left, _ := filepath.Glob(filepath.Join(dst, ".restore-*")); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}

	// With force the old files are kept aside, the WAL of the old database included (it must
	// never be replayed onto the restored one).
	m, err := Restore(zp, dst, true)
	if err != nil || m.Domain != "painel.duckdns.org" {
		t.Fatalf("force: %+v, %v", m, err)
	}
	for name, body := range map[string]string{"panel.db": "antigo", "panel.db-wal": "wal antigo", "secret.key": "chave antiga"} {
		kept, _ := filepath.Glob(filepath.Join(dst, name+".antes-restauracao-*"))
		if len(kept) != 1 {
			t.Fatalf("%s kept as %v", name, kept)
		}
		if got, _ := os.ReadFile(kept[0]); string(got) != body {
			t.Fatalf("%s kept %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "panel.db-wal")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old wal still next to the restored db: %v", err)
	}
	box, err := secret.LoadOrCreateKey(filepath.Join(dst, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.Open(filepath.Join(dst, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if env, err := rs.GetEnv("bot00001"); err != nil || env["TOKEN"] != "segredo" {
		t.Fatalf("env %v, %v", env, err)
	}
}

// writeZip builds a zip from name → body (a name ending in / makes a directory entry).
func writeZip(t *testing.T, entries [][2]string) string {
	t.Helper()
	zp := filepath.Join(t.TempDir(), "x.zip")
	f, err := os.Create(zp)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		w, err := zw.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(e[0], "/") { // a directory entry
			continue
		}
		if _, err := io.WriteString(w, e[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return zp
}

// validEntries returns the entries of a real snapshot, to be tampered with.
func validEntries(t *testing.T) [][2]string {
	t.Helper()
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)
	zr, err := zip.OpenReader(zp)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var out [][2]string
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out = append(out, [2]string{f.Name, string(b)})
	}
	return out
}

func TestRestoreRejectsHostileEntries(t *testing.T) {
	good := validEntries(t)
	for _, bad := range []string{"../x", "acme/../../x", "/etc/passwd", "acme/../panel.db", `acme\..\x`, "outro.txt", "acme/", "panel.db/x", "C:/x", "acme//x"} {
		entries := append(append([][2]string(nil), good...), [2]string{bad, "mal"})
		zp := writeZip(t, entries)
		dst := t.TempDir()
		if _, err := Restore(zp, dst, false); err == nil {
			t.Errorf("%q accepted", bad)
		}
		if names, _ := os.ReadDir(dst); len(names) != 0 {
			t.Errorf("%q: wrote %v", bad, names)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "x")); err == nil {
			t.Errorf("%q escaped the data dir", bad)
		}
	}
}

func TestRestoreRejectsBrokenBackups(t *testing.T) {
	good := validEntries(t)
	replace := func(name, body string) [][2]string {
		var out [][2]string
		for _, e := range good {
			if e[0] == name {
				if body == "\x00drop" {
					continue
				}
				e[1] = body
			}
			out = append(out, e)
		}
		return out
	}
	for what, entries := range map[string][][2]string{
		"no db":         replace("panel.db", "\x00drop"),
		"no key":        replace("secret.key", "\x00drop"),
		"no manifest":   replace("manifest.json", "\x00drop"),
		"short key":     replace("secret.key", "curta"),
		"wrong key":     replace("secret.key", strings.Repeat("k", 32)),
		"not sqlite":    replace("panel.db", "isto não é um banco"),
		"bad manifest":  replace("manifest.json", "{"),
		"newer format":  replace("manifest.json", `{"version":99,"domain":"painel.duckdns.org"}`),
		"duplicate key": append(append([][2]string(nil), good...), [2]string{"secret.key", strings.Repeat("k", 32)}),
	} {
		zp := writeZip(t, entries)
		dst := t.TempDir()
		if _, err := Restore(zp, dst, false); err == nil {
			t.Errorf("%s: accepted", what)
		}
		if _, err := os.Stat(filepath.Join(dst, "panel.db")); err == nil {
			t.Errorf("%s: panel.db written", what)
		}
		if left, _ := filepath.Glob(filepath.Join(dst, ".restore-*")); len(left) != 0 {
			t.Errorf("%s: leftovers %v", what, left)
		}
	}
	// A file that is no zip at all.
	junk := filepath.Join(t.TempDir(), "x.zip")
	os.WriteFile(junk, []byte("nada"), 0o600)
	if _, err := Restore(junk, t.TempDir(), false); err == nil {
		t.Error("junk accepted")
	}
}

func TestManifestJSON(t *testing.T) {
	b, _ := json.Marshal(Manifest{Version: 1, Domain: "a.duckdns.org"})
	for _, k := range []string{`"version":1`, `"createdAt"`, `"domain":"a.duckdns.org"`} {
		if !strings.Contains(string(b), k) {
			t.Fatalf("%s missing in %s", k, b)
		}
	}
}

// A restored panel must not act on the tombstones of the day of its snapshot: they may name
// copies that are live by now (a move that finished after the snapshot), which the hub would
// delete. Restore clears them, and says which.
func TestRestoreClearsTombstones(t *testing.T) {
	dir, st := panelDir(t)
	if _, err := st.AddTombstone("bot00001", "node0002"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddTombstone("bot00009", "node0003"); err != nil {
		t.Fatal(err)
	}
	zp := snapshotFile(t, st, dir)
	dst := t.TempDir()
	m, err := Restore(zp, dst, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.DroppedTombstones, ",") != "bot00001@node0002,bot00009@node0003" {
		t.Fatalf("dropped %v", m.DroppedTombstones)
	}
	box, err := secret.LoadOrCreateKey(filepath.Join(dst, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	rs, err := store.Open(filepath.Join(dst, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	for _, n := range []string{"node0002", "node0003"} {
		if ids, err := rs.ListTombstones(n); err != nil || len(ids) != 0 {
			t.Fatalf("%s: %v %v", n, ids, err)
		}
	}
	if b, err := rs.GetBot("bot00001"); err != nil || b.Name != "Meu bot" {
		t.Fatalf("bot %+v %v", b, err)
	}
}
