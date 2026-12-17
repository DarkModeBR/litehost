package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func eq(t *testing.T, name string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func planFixture() (current, old Manifest, zip []string) {
	old = Manifest{"index.js": "h1", "config.json": "h2"}
	current = Manifest{"index.js": "h1", "config.json": "h9", "data.db": "h3", "data.db-wal": "h4", "data.db-shm": "h5"}
	zip = []string{"index.js", "config.json", "data.db", "new.js"}
	return
}

func TestPlanUpdateKeepsBotData(t *testing.T) {
	c, o, z := planFixture()
	p := PlanUpdate(c, o, z, nil, false)
	eq(t, "DataFiles", p.DataFiles, []string{"config.json", "data.db", "data.db-shm", "data.db-wal"})
	eq(t, "Conflicts", p.Conflicts, []string{"config.json", "data.db"})
	eq(t, "Write", p.Write, []string{"index.js", "new.js"})
}

func TestPlanUpdateOverwriteSelected(t *testing.T) {
	c, o, z := planFixture()
	p := PlanUpdate(c, o, z, []string{"config.json"}, false)
	eq(t, "Write", p.Write, []string{"config.json", "index.js", "new.js"})
}

func TestPlanUpdateReplaceAll(t *testing.T) {
	c, o, z := planFixture()
	p := PlanUpdate(c, o, z, nil, true)
	eq(t, "Write", p.Write, []string{"config.json", "data.db", "index.js", "new.js"})
}

func TestNextManifest(t *testing.T) {
	old := Manifest{"index.js": "h1", "config.json": "h2"}
	cur := Manifest{"index.js": "h1", "config.json": "h9", "data.db": "h3"}
	written := Manifest{"new.js": "h7"}
	got := NextManifest(old, cur, written)
	want := Manifest{"index.js": "h1", "new.js": "h7"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestHashTreeSkipsIgnored(t *testing.T) {
	d := t.TempDir()
	for _, f := range []string{"a.js", "node_modules/x.js", ".venv/y"} {
		p := filepath.Join(d, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	m, err := HashTree(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 1 || m["a.js"] == "" {
		t.Errorf("keys = %v", m)
	}
}

func TestManifestSaveLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "m.json")
	m := Manifest{"a": "1"}
	if err := m.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := LoadManifest(p)
	if err != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("got %v err %v", got, err)
	}
	empty, err := LoadManifest(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing: %v %v", empty, err)
	}
}

func TestLoadManifestSymlinkRejected(t *testing.T) {
	d := t.TempDir()
	real := filepath.Join(d, "real.json")
	os.WriteFile(real, []byte(`{"a":"1"}`), 0o600)
	link := filepath.Join(d, "m.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := LoadManifest(link); err == nil {
		t.Error("expected error for symlink")
	}
}

func TestLoadManifestOversize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.json")
	big := make([]byte, maxManifestSize+1)
	for i := range big {
		big[i] = ' '
	}
	os.WriteFile(p, big, 0o600)
	if _, err := LoadManifest(p); err == nil {
		t.Error("expected error for oversize")
	}
}

// M17: an update hashes only what the extraction wrote; big data files it kept are never read.
func TestHashFilesOnlyNamedPaths(t *testing.T) {
	d := t.TempDir()
	for _, f := range []string{"a.js", "lib/b.js", "data.db", "node_modules/x.js"} {
		p := filepath.Join(d, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(f), 0o644)
	}
	os.Mkdir(filepath.Join(d, "dir"), 0o755)
	m, err := HashFiles(d, []string{"a.js", "lib/b.js", "gone.js", "node_modules/x.js", "dir"})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := HashTree(d)
	want := Manifest{"a.js": all["a.js"], "lib/b.js": all["lib/b.js"]}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("got %v want %v", m, want)
	}
	if _, err := HashFiles(d, []string{"../escape"}); err == nil {
		t.Fatal("a path outside dir must be an error")
	}
}
