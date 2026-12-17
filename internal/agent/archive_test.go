package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// writeApp writes files (slash paths) under the bot's app dir.
func writeApp(t *testing.T, e *depEnv, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(e.lay.AppDir(tid), filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func openTestDB(t *testing.T, path string, wal bool) *sql.DB {
	t.Helper()
	q := url.Values{}
	if wal {
		q.Add("_pragma", "journal_mode(WAL)")
	}
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// archiveZip runs Archive into memory and returns the zip's entries by name.
func archiveZip(t *testing.T, e *depEnv) map[string][]byte {
	t.Helper()
	var buf bytes.Buffer
	if err := e.d.Archive(context.Background(), tid, &buf); err != nil {
		t.Fatal(err)
	}
	return readZip(t, buf.Bytes())
}

func readZip(t *testing.T, b []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		c, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, dup := out[f.Name]; dup {
			t.Fatalf("duplicate entry %q", f.Name)
		}
		out[f.Name] = c
	}
	return out
}

func names(m map[string][]byte) []string {
	var out []string
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func TestArchiveSkipsIgnoredAndWal(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	writeApp(t, e, map[string]string{
		"node_modules/x/index.js": "dep",
		"sub/.venv/lib.py":        "dep",
		"sub/keep.txt":            "data",
		".litehost/manifest.json": `{"planted":"x"}`,
		".litehost/other":         "planted",
		"Thumbs.db":               "junk",
	})
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "secret.txt")
		os.WriteFile(outside, []byte("secret"), 0o600)
		if err := os.Symlink(outside, filepath.Join(e.lay.AppDir(tid), "link.txt")); err != nil {
			t.Fatal(err)
		}
	}
	got := archiveZip(t, e)
	want := []string{".litehost/manifest.json", "index.js", "package.json", "sub/keep.txt"}
	if n := names(got); !equalStrings(n, want) {
		t.Fatalf("entries = %v, want %v", n, want)
	}
	if string(got["sub/keep.txt"]) != "data" || string(got["index.js"]) != "v1" {
		t.Fatalf("content: %q %q", got["sub/keep.txt"], got["index.js"])
	}
	var m Manifest
	if err := json.Unmarshal(got[".litehost/manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	cur, err := LoadManifest(e.lay.ManifestPath(tid))
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m["index.js"] != cur["index.js"] || m["package.json"] != cur["package.json"] {
		t.Fatalf("manifest in zip = %v, want %v", m, cur)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestArchiveUnknownBot(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	var buf bytes.Buffer
	if err := e.d.Archive(context.Background(), tid, &buf); err != errNoBot {
		t.Fatalf("err = %v", err)
	}
	if err := e.d.Archive(context.Background(), "../x", &buf); err == nil {
		t.Fatal("invalid id accepted")
	}
}

func TestArchiveSnapshotsLiveSQLite(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	dbPath := filepath.Join(e.lay.AppDir(tid), "data", "bot.sqlite") // detected by header, not extension
	os.MkdirAll(filepath.Dir(dbPath), 0o755)
	db := openTestDB(t, dbPath, true)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE t(id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		if _, err := db.Exec(`INSERT INTO t(v) VALUES (?)`, "seed-row-with-some-payload"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dbPath + "-wal"); err != nil {
		t.Fatalf("test db is not in WAL mode: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var inserted atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			tx, err := db.Begin()
			if err != nil {
				continue
			}
			for j := 0; j < 20; j++ {
				tx.Exec(`INSERT INTO t(v) VALUES (?)`, "live-row-with-some-payload")
			}
			if tx.Commit() == nil {
				inserted.Add(20)
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	var buf bytes.Buffer
	err := e.d.Archive(context.Background(), tid, &buf)
	time.Sleep(20 * time.Millisecond)
	cancel()
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if inserted.Load() == 0 {
		t.Fatal("writer made no progress")
	}
	got := readZip(t, buf.Bytes())
	for n := range got {
		if filepath.Ext(n) == ".sqlite-wal" || filepath.Ext(n) == ".sqlite-shm" {
			t.Fatalf("sidecar %q in zip", n)
		}
	}
	snap, ok := got["data/bot.sqlite"]
	if !ok {
		t.Fatalf("db missing: %v", names(got))
	}
	out := filepath.Join(t.TempDir(), "restored.db")
	if err := os.WriteFile(out, snap, 0o600); err != nil {
		t.Fatal(err)
	}
	rdb := openTestDB(t, out, false)
	var res string
	if err := rdb.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		t.Fatalf("integrity_check = %q, %v", res, err)
	}
	var n int
	if err := rdb.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil || n < 200 {
		t.Fatalf("rows = %d, %v", n, err)
	}
	if n%20 != 0 {
		t.Fatalf("snapshot holds a partial transaction: %d rows", n)
	}
	// The snapshot's temp files are gone.
	if ents, _ := os.ReadDir(filepath.Join(e.lay.DataRoot, "tmp")); len(ents) != 0 {
		t.Fatalf("tmp leftovers: %v", ents)
	}
}

func TestArchiveFailsWithoutDiskForSnapshot(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	dbPath := filepath.Join(e.lay.AppDir(tid), "data.db")
	db := openTestDB(t, dbPath, false)
	if _, err := db.Exec(`CREATE TABLE t(v TEXT); INSERT INTO t VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	fi, _ := os.Stat(dbPath)
	var asked string
	e.d.freeBytes = func(p string) (uint64, error) {
		asked = p
		return uint64(fi.Size()), nil // < 1.2 × size
	}
	var buf bytes.Buffer
	err := e.d.Archive(context.Background(), tid, &buf)
	if err == nil || err.Error() != "Espaço em disco insuficiente para copiar o banco data.db." {
		t.Fatalf("err = %v", err)
	}
	if asked != filepath.Join(e.lay.DataRoot, "tmp") {
		t.Fatalf("free space checked on %q", asked)
	}
	if ents, _ := os.ReadDir(filepath.Join(e.lay.DataRoot, "tmp")); len(ents) != 0 {
		t.Fatalf("tmp leftovers: %v", ents)
	}
	// Enough space: the same archive works.
	e.d.freeBytes = func(string) (uint64, error) { return uint64(fi.Size())*2 + 1, nil }
	if got := archiveZip(t, e); got["data.db"] == nil {
		t.Fatalf("db missing: %v", names(got))
	}
}

func TestArchiveSnapshotFailureFailsArchive(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	// A file with the SQLite header that is not a valid database must fail the backup,
	// never fall back to a raw copy.
	writeApp(t, e, map[string]string{"broken.db": "SQLite format 3\x00" + string(make([]byte, 200))})
	var buf bytes.Buffer
	if err := e.d.Archive(context.Background(), tid, &buf); err == nil {
		t.Fatal("broken database archived")
	}
	if ents, _ := os.ReadDir(filepath.Join(e.lay.DataRoot, "tmp")); len(ents) != 0 {
		t.Fatalf("tmp leftovers: %v", ents)
	}
}

// sqliteFile creates a small SQLite database at the app path rel.
func sqliteFile(t *testing.T, e *depEnv, rel string) {
	t.Helper()
	p := filepath.Join(e.lay.AppDir(tid), filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	db := openTestDB(t, p, false)
	if _, err := db.Exec(`CREATE TABLE t(v TEXT); INSERT INTO t VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
}

func TestArchiveSkipsSidecarsOnlyBesideSQLite(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	sqliteFile(t, e, "data.db")
	sqliteFile(t, e, "sub/old.db")
	writeApp(t, e, map[string]string{
		"data.db-wal":        "wal",
		"data.db-shm":        "shm",
		"sub/old.db-journal": "",          // empty: not a hot journal
		"trade-journal":      "user data", // no sibling "trade"
		"notes.txt":          "plain text",
		"notes.txt-wal":      "user data", // sibling is not a database
		"audit-shm":          "user data",
	})
	got := archiveZip(t, e)
	want := []string{".litehost/manifest.json", "audit-shm", "data.db", "index.js", "notes.txt", "notes.txt-wal",
		"package.json", "sub/old.db", "trade-journal"}
	if n := names(got); !equalStrings(n, want) {
		t.Fatalf("entries = %v, want %v", n, want)
	}
}

func TestArchiveToleratesVanishingPaths(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	writeApp(t, e, map[string]string{"a.txt": "a", "cache/tmp1": "x", "cache/deep/tmp2": "y", "z.txt": "z"})
	e.d.archiveVisit = func(rel string) {
		if rel == "a.txt" { // the bot removes its cache dir while the walk is under way
			os.RemoveAll(filepath.Join(e.lay.AppDir(tid), "cache"))
			os.Remove(filepath.Join(e.lay.AppDir(tid), "z.txt"))
		}
	}
	got := archiveZip(t, e)
	want := []string{".litehost/manifest.json", "a.txt", "index.js", "package.json"}
	if n := names(got); !equalStrings(n, want) {
		t.Fatalf("entries = %v, want %v", n, want)
	}
}
