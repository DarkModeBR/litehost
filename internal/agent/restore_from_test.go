package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

// archiveFile runs Archive into a zip file and returns its path.
func archiveFile(t *testing.T, e *depEnv) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "backup.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.d.Archive(context.Background(), tid, f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// botDirLeftovers lists staging/aside dirs left in the bot dir.
func botDirLeftovers(t *testing.T, e *depEnv) []string {
	t.Helper()
	ents, _ := os.ReadDir(e.lay.BotDir(tid))
	var out []string
	for _, en := range ents {
		if strings.HasPrefix(en.Name(), "app.") || strings.HasPrefix(en.Name(), ".manifest") {
			out = append(out, en.Name())
		}
	}
	return out
}

func TestRestoreFromRestoresManifest(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	writeApp(t, e, map[string]string{"data.json": `{"n":1}`, "sub/state.txt": "s1"})
	origManifest := rd(t, e.lay.ManifestPath(tid))
	backup := archiveFile(t, e)

	// The bot moves on: new code, data changed, a file added.
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}", "extra.js": "x"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	writeApp(t, e, map[string]string{"data.json": `{"n":2}`, "new.txt": "later"})
	os.MkdirAll(e.lay.PrevDir(tid), 0o700)
	e.fr.Calls = nil

	if err := e.d.RestoreFrom(context.Background(), tid, backup, RestoreArgs{}); err != nil {
		t.Fatal(err)
	}
	app := e.lay.AppDir(tid)
	if got := rd(t, filepath.Join(app, "index.js")); got != "v1" {
		t.Fatalf("index.js = %q", got)
	}
	if got := rd(t, filepath.Join(app, "data.json")); got != `{"n":1}` {
		t.Fatalf("data.json = %q", got)
	}
	if got := rd(t, filepath.Join(app, "sub", "state.txt")); got != "s1" {
		t.Fatalf("state = %q", got)
	}
	for _, gone := range []string{"extra.js", "new.txt", ".litehost"} {
		if _, err := os.Lstat(filepath.Join(app, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still present: %v", gone, err)
		}
	}
	got, _ := LoadManifest(e.lay.ManifestPath(tid))
	orig := Manifest{}
	if err := json.Unmarshal([]byte(origManifest), &orig); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(orig) || got["index.js"] != orig["index.js"] || got["package.json"] != orig["package.json"] {
		t.Fatalf("manifest = %v, want %v", got, orig)
	}
	if _, ok := got["data.json"]; ok {
		t.Fatal("data file became code")
	}
	if _, err := os.Lstat(e.lay.PrevDir(tid)); !os.IsNotExist(err) {
		t.Fatalf("stale prev/ kept: %v", err)
	}
	if l := botDirLeftovers(t, e); len(l) != 0 {
		t.Fatalf("leftovers: %v", l)
	}
	for _, c := range []string{"systemctl stop", "chown -R -h -P lh-" + tid + ":lh-" + tid, "systemd-run", "systemctl start"} {
		if e.fr.Count(c) == 0 {
			t.Errorf("missing %q in %v", c, e.fr.Calls)
		}
	}
	if e.d.State.InstallFailed(tid) {
		t.Fatal("install marked failed")
	}
}

func TestRestoreFromRejectsZipSlip(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	e.fr.Calls = nil
	outside := filepath.Join(e.lay.BotDir(tid), "evil.txt")
	for _, name := range []string{"../evil.txt", "../../evil.txt", "/etc/evil.txt", "a/../../evil.txt"} {
		z := mkZip(t, map[string]string{"index.js": "pwned", name: "x"})
		err := e.d.RestoreFrom(context.Background(), tid, z, RestoreArgs{})
		if !errors.Is(err, zipx.ErrUnsafePath) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Fatal("wrote outside app/")
	}
	if got := rd(t, filepath.Join(e.lay.AppDir(tid), "index.js")); got != "v1" {
		t.Fatalf("app changed: %q", got)
	}
	if e.fr.Count("systemctl stop") != 0 {
		t.Fatal("bot stopped for an invalid zip")
	}
	if l := botDirLeftovers(t, e); len(l) != 0 {
		t.Fatalf("leftovers: %v", l)
	}
}

func TestRestoreFromFailureKeepsOldApp(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *depEnv)
	}{
		{"stop fails", func(e *depEnv) { e.fr.Set("systemctl stop", "", errors.New("falhou")) }},
		{"swap fails", func(e *depEnv) {
			e.d.rename = func(oldp, newp string) error {
				if strings.Contains(filepath.Base(oldp), "app.restore-") {
					return errors.New("rename falhou")
				}
				return os.Rename(oldp, newp)
			}
		}},
		{"aside fails", func(e *depEnv) {
			e.d.rename = func(oldp, newp string) error {
				if filepath.Base(oldp) == "app" {
					return errors.New("rename falhou")
				}
				return os.Rename(oldp, newp)
			}
		}},
		{"low disk", func(e *depEnv) {
			e.d.freeBytes = func(string) (uint64, error) { return 10, nil }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newDep(t, newRunning(), nil)
			create(t, e, true)
			writeApp(t, e, map[string]string{"data.json": "old-data"})
			before := rd(t, e.lay.ManifestPath(tid))
			z := mkZip(t, map[string]string{"index.js": "v9", "data.json": "new-data"})
			tc.setup(e)
			e.fr.Calls = nil
			if err := e.d.RestoreFrom(context.Background(), tid, z, RestoreArgs{}); err == nil {
				t.Fatal("restore succeeded")
			}
			app := e.lay.AppDir(tid)
			if rd(t, filepath.Join(app, "index.js")) != "v1" || rd(t, filepath.Join(app, "data.json")) != "old-data" {
				t.Fatal("old app not intact")
			}
			if rd(t, e.lay.ManifestPath(tid)) != before {
				t.Fatal("manifest changed")
			}
			if e.d.State.InstallFailed(tid) {
				t.Fatal("marked install_failed")
			}
			if l := botDirLeftovers(t, e); len(l) != 0 {
				t.Fatalf("leftovers: %v", l)
			}
			if e.fr.Count("systemd-run") != 0 {
				t.Fatal("install ran")
			}
			// Stopped for the swap → started again (the bot was enabled).
			if e.fr.Count("systemctl stop") > 0 && tc.name != "stop fails" && e.fr.Count("systemctl start") == 0 {
				t.Fatalf("bot not resumed: %v", e.fr.Calls)
			}
		})
	}
}

func TestRestoreFromCreate(t *testing.T) {
	src := newDep(t, newRunning(), nil)
	create(t, src, true)
	writeApp(t, src, map[string]string{"data.json": "d"})
	backup := archiveFile(t, src)

	e := newDep(t, newRunning(), nil)
	sp := spec(true)
	sp.Name = "Movido"
	if err := e.d.RestoreFrom(context.Background(), tid, backup, RestoreArgs{Create: true}); err == nil {
		t.Fatal("create without spec accepted")
	}
	other := spec(true)
	other.ID = "zzzz9999"
	if err := e.d.RestoreFrom(context.Background(), tid, backup, RestoreArgs{Create: true, Spec: &other}); err == nil {
		t.Fatal("spec for another bot accepted")
	}
	if _, ok := e.d.State.Get(tid); ok {
		t.Fatal("bot recorded after a refused create")
	}
	err := e.d.RestoreFrom(context.Background(), tid, backup, RestoreArgs{Create: true, Spec: &sp, Env: map[string]string{"TOKEN": "t"}})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := e.d.State.Get(tid)
	if !ok || got.Name != "Movido" {
		t.Fatalf("state: %+v %v", got, ok)
	}
	if rd(t, filepath.Join(e.lay.AppDir(tid), "data.json")) != "d" || rd(t, filepath.Join(e.lay.AppDir(tid), "index.js")) != "v1" {
		t.Fatal("app not restored")
	}
	if !strings.Contains(rd(t, e.lay.EnvPath(tid)), "TOKEN=") {
		t.Fatal("env not written")
	}
	if _, err := os.Stat(e.lay.UnitPath(tid)); err != nil {
		t.Fatal(err)
	}
	if rd(t, e.lay.ManifestPath(tid)) != rd(t, src.lay.ManifestPath(tid)) {
		t.Fatal("manifest not restored")
	}
	if e.fr.Count("useradd") == 0 || e.fr.Count("systemctl start") == 0 {
		t.Fatalf("calls: %v", e.fr.Calls)
	}
	// A second create of the same bot is refused.
	if err := e.d.RestoreFrom(context.Background(), tid, backup, RestoreArgs{Create: true, Spec: &sp}); err != errExists {
		t.Fatalf("err = %v", err)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{e.lay.BotDir(tid): 0o711, e.lay.AppDir(tid): 0o700, e.lay.HomeDir(tid): 0o700} {
			if fi, err := os.Lstat(p); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: %v %v", p, fi.Mode(), err)
			}
		}
	}
}

func TestRestoreFromUnknownBotAndBusy(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	z := mkZip(t, map[string]string{"index.js": "v1"})
	if err := e.d.RestoreFrom(context.Background(), tid, z, RestoreArgs{}); err != errNoBot {
		t.Fatalf("err = %v", err)
	}
	create(t, e, true)
	unlock, err := e.d.lock(tid)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := e.d.RestoreFrom(context.Background(), tid, z, RestoreArgs{}); err != ErrBusy {
		t.Fatalf("err = %v", err)
	}
}

func TestRestoreFromWithoutManifestTreatsFilesAsCode(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	z := mkZip(t, map[string]string{"index.js": "v5", "lib/a.js": "a"})
	if err := e.d.RestoreFrom(context.Background(), tid, z, RestoreArgs{}); err != nil {
		t.Fatal(err)
	}
	m, _ := LoadManifest(e.lay.ManifestPath(tid))
	if len(m) != 2 || m["index.js"] == "" || m["lib/a.js"] == "" {
		t.Fatalf("manifest = %v", m)
	}
}
