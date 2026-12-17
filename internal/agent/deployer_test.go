package agent

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"litehost/internal/protocol"
)

const tid = "abcd1234"

func mkZip(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "up.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for n, c := range files {
		fw, _ := w.Create(n)
		fw.Write([]byte(c))
	}
	w.Close()
	f.Close()
	return p
}

type depEnv struct {
	d      *Deployer
	fr     *FakeRunner
	lay    Layout
	events []protocol.Envelope
	zip    string
	mu     sync.Mutex
}

func newDep(t *testing.T, fr *FakeRunner, r Runner) *depEnv {
	t.Helper()
	root := t.TempDir()
	lay := Layout{filepath.Join(root, "data"), filepath.Join(root, "etc"), filepath.Join(root, "units")}
	st, err := LoadState(lay.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if r == nil {
		r = fr
	}
	e := &depEnv{fr: fr, lay: lay}
	e.d = &Deployer{Lay: lay, Sys: &System{R: r, Lay: lay}, State: st,
		Fetch: func(ctx context.Context, id, versionID string) (string, func(), error) {
			return e.zip, func() {}, nil
		},
		Emit: func(env protocol.Envelope) { e.mu.Lock(); e.events = append(e.events, env); e.mu.Unlock() }}
	return e
}

func (e *depEnv) statuses() []protocol.BotStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []protocol.BotStatus
	for _, ev := range e.events {
		if ev.Type == protocol.TypeBotStatus {
			var s protocol.BotState
			ev.Decode(&s)
			out = append(out, s.Status)
		}
	}
	return out
}

func (e *depEnv) called(prefix string) int {
	n := 0
	for _, c := range e.fr.Calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func spec(enabled bool) protocol.BotSpec {
	return protocol.BotSpec{ID: tid, Name: "Bot", Language: protocol.LangNode, Entry: "index.js", MemoryMB: 128, Enabled: enabled}
}

func newRunning() *FakeRunner {
	fr := &FakeRunner{}
	fr.On("id -u", "", errors.New("no such user"))
	fr.On("systemctl show", "active\nrunning\n", nil)
	return fr
}

func create(t *testing.T, e *depEnv, enabled bool) {
	t.Helper()
	e.zip = mkZip(t, map[string]string{"index.js": "v1", "package.json": "{}"})
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(enabled), Env: map[string]string{"TOKEN": `a"b $c`}, Mode: "create"})
	if err != nil {
		t.Fatal(err)
	}
}

func rd(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDeployCreate(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	if rd(t, filepath.Join(e.lay.AppDir(tid), "index.js")) != "v1" {
		t.Fatal("index.js missing")
	}
	m, _ := LoadManifest(e.lay.ManifestPath(tid))
	if len(m) != 2 || m["index.js"] == "" || m["package.json"] == "" {
		t.Fatalf("manifest %v", m)
	}
	if !strings.Contains(rd(t, e.lay.UnitPath(tid)), "ExecStart=/usr/bin/node index.js") {
		t.Fatal("unit content")
	}
	if rd(t, e.lay.EnvPath(tid)) != "TOKEN=\"a\\\"b $c\"\n" {
		t.Fatalf("env %q", rd(t, e.lay.EnvPath(tid)))
	}
	if _, err := os.Stat(e.lay.HomeDir(tid)); err != nil {
		t.Fatal("home missing")
	}
	for _, p := range []string{"useradd", "systemd-run", "systemctl daemon-reload", "systemctl start"} {
		if e.called(p) == 0 {
			t.Errorf("missing call %s: %v", p, e.fr.Calls)
		}
	}
	// R7: chown only app and home.
	if e.called("chown") != 2 || strings.Contains(strings.Join(e.fr.Calls, "\n"), "bots/"+tid+"\n") {
		t.Errorf("chown calls: %v", e.fr.Calls)
	}
	for _, c := range e.fr.Calls {
		if strings.HasPrefix(c, "chown") && !strings.HasSuffix(c, "/app") && !strings.HasSuffix(c, "/home") {
			t.Errorf("unexpected chown %s", c)
		}
	}
	want := []protocol.BotStatus{protocol.StatusInstalling, protocol.StatusRunning}
	if got := e.statuses(); !reflect.DeepEqual(got, want) {
		t.Fatalf("statuses %v", got)
	}
}

func TestDeployInstallFailure(t *testing.T) {
	fr := newRunning()
	fr.OnStream("systemd-run", []string{"npm ERR! boom", "second line"}, errors.New("exit 1"))
	e := newDep(t, fr, nil)
	e.zip = mkZip(t, map[string]string{"index.js": "v1"})
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"})
	if err == nil {
		t.Fatal("want error")
	}
	st := e.statuses()
	if st[len(st)-1] != protocol.StatusInstallFailed {
		t.Fatalf("statuses %v", st)
	}
	if e.called("systemctl start") != 0 {
		t.Fatal("must not start")
	}
	log := rd(t, e.lay.InstallLogPath(tid))
	if !strings.Contains(log, "npm ERR! boom") || !strings.Contains(log, "second line") {
		t.Fatalf("log %q", log)
	}
	if e.d.Status(tid) != protocol.StatusInstallFailed {
		t.Fatal("status")
	}
	if err := e.d.Start(context.Background(), tid); err == nil || !strings.Contains(err.Error(), "A instalação falhou") {
		t.Fatalf("start err %v", err)
	}
	// Persisted.
	st2, _ := LoadState(e.lay.StatePath())
	if !st2.InstallFailed(tid) {
		t.Fatal("not persisted")
	}
}

// hookRunner runs fn before every Run whose call starts with prefix.
type hookRunner struct {
	*FakeRunner
	prefix string
	fn     func()
}

func (h *hookRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if strings.HasPrefix(strings.Join(append([]string{name}, args...), " "), h.prefix) {
		h.fn()
	}
	return h.FakeRunner.Run(ctx, name, args...)
}

func TestDeployUpdateKeepsData(t *testing.T) {
	fr := newRunning()
	var prevAtStop = true
	var e *depEnv
	hr := &hookRunner{FakeRunner: fr, prefix: "systemctl stop", fn: func() {
		_, err := os.Stat(e.lay.PrevDir(tid))
		prevAtStop = err == nil
	}}
	e = newDep(t, fr, hr)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	os.WriteFile(filepath.Join(app, "data.db"), []byte("bot-data"), 0o644)
	os.WriteFile(filepath.Join(app, "data.db-wal"), []byte("wal"), 0o644)
	os.WriteFile(filepath.Join(app, "data.db-shm"), []byte("shm"), 0o644)
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}", "data.db": "zip-data"})
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"})
	if err != nil {
		t.Fatal(err)
	}
	if prevAtStop {
		t.Fatal("prev existed when stop ran")
	}
	if _, err := os.Stat(e.lay.PrevDir(tid)); err != nil {
		t.Fatal("prev missing after update")
	}
	if rd(t, filepath.Join(app, "data.db")) != "bot-data" || rd(t, filepath.Join(app, "index.js")) != "v2" {
		t.Fatal("data kept / code updated")
	}
	if rd(t, filepath.Join(app, "data.db-wal")) != "wal" || rd(t, filepath.Join(app, "data.db-shm")) != "shm" {
		t.Fatal("wal/shm changed")
	}
	pm, _ := LoadManifest(e.lay.PrevManifestPath(tid))
	if len(pm) != 2 {
		t.Fatalf("prev manifest %v", pm)
	}
	m, _ := LoadManifest(e.lay.ManifestPath(tid))
	// Review Focus #3: all three SQLite files are data, never code.
	for _, n := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		if _, ok := m[n]; ok {
			t.Fatalf("%s must not be in manifest", n)
		}
		if _, ok := pm[n]; ok {
			t.Fatalf("%s must not be in prev manifest", n)
		}
	}
}

func TestUpdateKeepsSQLiteSidecarsEvenWhenZipHasThem(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	for _, n := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		os.WriteFile(filepath.Join(app, n), []byte("bot-"+n), 0o644)
	}
	zipFiles := []string{"index.js", "package.json", "data.db", "data.db-wal", "data.db-shm"}
	r, err := e.d.PreviewUpdate(context.Background(), tid, zipFiles)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.DataFiles, []string{"data.db", "data.db-shm", "data.db-wal"}) ||
		!reflect.DeepEqual(r.Conflicts, []string{"data.db", "data.db-shm", "data.db-wal"}) {
		t.Fatalf("preview %+v", r)
	}
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}",
		"data.db": "zip", "data.db-wal": "zip", "data.db-shm": "zip"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		if rd(t, filepath.Join(app, n)) != "bot-"+n {
			t.Fatalf("%s overwritten without being chosen", n)
		}
	}
	if err := e.d.Restore(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		if rd(t, filepath.Join(app, n)) != "bot-"+n {
			t.Fatalf("%s lost by restore", n)
		}
	}
}

func TestInstallingFlagPersistedDuringInstall(t *testing.T) {
	fr := newRunning()
	br := &blockRunner{FakeRunner: fr, started: make(chan struct{}), release: make(chan struct{})}
	e := newDep(t, fr, br)
	e.zip = mkZip(t, map[string]string{"index.js": "v1"})
	done := make(chan error)
	go func() { done <- e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"}) }()
	<-br.started
	// The agent dies mid-install: a restarted agent must not see a stopped, startable bot.
	st, err := LoadState(e.lay.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if !st.InstallFailed(tid) {
		t.Fatal("installing flag not persisted")
	}
	d2 := &Deployer{Lay: e.lay, Sys: e.d.Sys, State: st}
	if s := d2.Status(tid); s != protocol.StatusInstallFailed {
		t.Fatalf("after a crash: %v", s)
	}
	if err := d2.Start(context.Background(), tid); err == nil {
		t.Fatal("a half-installed bot must not start")
	}
	close(br.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st, _ = LoadState(e.lay.StatePath())
	if st.InstallFailed(tid) {
		t.Fatal("flag not cleared after a successful install")
	}
}

func TestBotDirModes(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	var modes []string
	e.d.chmod = func(p string, m os.FileMode) error {
		rel, _ := filepath.Rel(e.lay.DataRoot, p)
		modes = append(modes, fmt.Sprintf("%s %o", filepath.ToSlash(rel), m))
		return os.Chmod(p, m)
	}
	create(t, e, true)
	for _, w := range []string{"bots/abcd1234 711", "bots/abcd1234/app 700", "bots/abcd1234/home 700", "bots/abcd1234/install.log 600"} {
		found := false
		for _, m := range modes {
			found = found || m == w
		}
		if !found {
			t.Errorf("missing chmod %q in %v", w, modes)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	for p, want := range map[string]os.FileMode{
		e.lay.BotDir(tid): 0o711, e.lay.AppDir(tid): 0o700, e.lay.HomeDir(tid): 0o700, e.lay.InstallLogPath(tid): 0o600,
	} {
		if fi, err := os.Lstat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, fi.Mode(), err)
		}
	}
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(e.lay.PrevDir(tid)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("prev: %v %v", fi.Mode(), err)
	}
}

func TestUpdateReplaceAllAndOverwrite(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, false)
	app := e.lay.AppDir(tid)
	os.WriteFile(filepath.Join(app, "data.db"), []byte("bot-data"), 0o644)
	os.WriteFile(filepath.Join(app, "stale.txt"), []byte("x"), 0o644)
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "data.db": "zip-data"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(false), Mode: "update", ReplaceAll: true}); err != nil {
		t.Fatal(err)
	}
	if rd(t, filepath.Join(app, "data.db")) != "zip-data" {
		t.Fatal("replaceAll should overwrite")
	}
	if _, err := os.Stat(filepath.Join(app, "stale.txt")); err == nil {
		t.Fatal("stale should be removed")
	}
	m, _ := LoadManifest(e.lay.ManifestPath(tid))
	if len(m) != 2 {
		t.Fatalf("manifest %v", m)
	}
}

func TestPreviewUpdate(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	os.WriteFile(filepath.Join(app, "data.db"), []byte("d"), 0o644)
	os.WriteFile(filepath.Join(app, "data.db-wal"), []byte("w"), 0o644)
	r, err := e.d.PreviewUpdate(context.Background(), tid, []string{"index.js", "data.db"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Conflicts, []string{"data.db"}) || !reflect.DeepEqual(r.DataFiles, []string{"data.db", "data.db-wal"}) {
		t.Fatalf("%+v", r)
	}
}

func TestRestore(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	if err := e.d.Restore(context.Background(), tid); err == nil || err.Error() != "Não há versão anterior para restaurar." {
		t.Fatalf("err %v", err)
	}
	if e.called("systemctl stop") != 0 {
		t.Fatal("must not stop when no prev")
	}
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	if err := e.d.Restore(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	if rd(t, filepath.Join(e.lay.AppDir(tid), "index.js")) != "v1" {
		t.Fatal("not restored")
	}
	m, _ := LoadManifest(e.lay.ManifestPath(tid))
	if len(m) != 2 {
		t.Fatalf("manifest %v", m)
	}
}

func TestDelete(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	if err := e.d.Delete(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{e.lay.BotDir(tid), e.lay.UnitPath(tid), e.lay.EnvPath(tid)} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s still exists", p)
		}
	}
	if _, ok := e.d.State.Get(tid); ok {
		t.Fatal("state remains")
	}
	if e.called("userdel") != 1 {
		t.Fatal("userdel missing")
	}
}

func TestDeleteBestEffort(t *testing.T) {
	fr := newRunning()
	fr.On("systemctl stop", "", errors.New("boom"))
	e := newDep(t, fr, nil)
	create(t, e, true)
	if err := e.d.Delete(context.Background(), tid); err == nil {
		t.Fatal("want first error")
	}
	if e.called("userdel") != 1 {
		t.Fatal("must continue")
	}
	if _, ok := e.d.State.Get(tid); ok {
		t.Fatal("state remains")
	}
}

type blockRunner struct {
	*FakeRunner
	started, release chan struct{}
}

func (b *blockRunner) Stream(ctx context.Context, onLine func(string), name string, args ...string) error {
	close(b.started)
	<-b.release
	return b.FakeRunner.Stream(ctx, onLine, name, args...)
}

func TestBusy(t *testing.T) {
	fr := newRunning()
	br := &blockRunner{FakeRunner: fr, started: make(chan struct{}), release: make(chan struct{})}
	e := newDep(t, fr, br)
	e.zip = mkZip(t, map[string]string{"index.js": "v1"})
	done := make(chan error)
	go func() {
		done <- e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"})
	}()
	<-br.started
	if e.d.Status(tid) != protocol.StatusInstalling {
		t.Fatalf("status %v", e.d.Status(tid))
	}
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v", err)
	}
	close(br.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestInvalidIDNoActivity(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	ctx := context.Background()
	bad := "../etc"
	s := spec(true)
	s.ID = bad
	errs := []error{
		e.d.Deploy(ctx, protocol.DeployReq{Spec: s, Mode: "create"}),
		e.d.Start(ctx, bad), e.d.Stop(ctx, bad), e.d.Restart(ctx, bad),
		e.d.Restore(ctx, bad), e.d.Delete(ctx, bad), e.d.SetEnv(ctx, bad, nil), e.d.SetConfig(ctx, s),
	}
	_, perr := e.d.PreviewUpdate(ctx, bad, nil)
	errs = append(errs, perr)
	for i, err := range errs {
		if err == nil {
			t.Errorf("op %d accepted bad id", i)
		}
	}
	if len(e.fr.Calls) != 0 {
		t.Fatalf("calls %v", e.fr.Calls)
	}
}

func TestStartStopSetEnvSetConfig(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, false)
	ctx := context.Background()
	if err := e.d.Start(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if sp, _ := e.d.State.Get(tid); !sp.Enabled {
		t.Fatal("enabled")
	}
	n := e.called("systemctl restart")
	if err := e.d.SetEnv(ctx, tid, map[string]string{"A": "1"}); err != nil {
		t.Fatal(err)
	}
	if rd(t, e.lay.EnvPath(tid)) != "A=\"1\"\n" || e.called("systemctl restart") != n+1 {
		t.Fatal("setenv")
	}
	// WriteEnv (a bot site's PORT): the file only, the panel offers the restart.
	if err := e.d.WriteEnv(ctx, tid, map[string]string{"A": "1", "PORT": "3000"}); err != nil {
		t.Fatal(err)
	}
	if rd(t, e.lay.EnvPath(tid)) != "A=\"1\"\nPORT=\"3000\"\n" || e.called("systemctl restart") != n+1 {
		t.Fatal("writeenv restarted the bot or wrote the wrong file")
	}
	if err := e.d.WriteEnv(ctx, "zzzz9999", nil); err == nil {
		t.Fatal("writeenv for an unknown bot")
	}
	s := spec(false) // incoming Enabled must be ignored
	s.MemoryMB = 256
	if err := e.d.SetConfig(ctx, s); err != nil {
		t.Fatal(err)
	}
	sp, _ := e.d.State.Get(tid)
	if !sp.Enabled || sp.MemoryMB != 256 || !strings.Contains(rd(t, e.lay.UnitPath(tid)), "MemoryMax=256M") {
		t.Fatalf("setconfig %+v", sp)
	}
	if err := e.d.Stop(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if sp, _ := e.d.State.Get(tid); sp.Enabled {
		t.Fatal("disabled")
	}
	bad := spec(true)
	bad.MemoryMB = 1
	if err := e.d.SetConfig(ctx, bad); err == nil {
		t.Fatal("invalid config accepted")
	}
}

func TestStatePersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent", "state.json")
	s, err := LoadState(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(spec(true)); err != nil {
		t.Fatal(err)
	}
	s.SetInstallFailed(tid, true)
	s2, err := LoadState(p)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get(tid)
	if !ok || got != spec(true) || !s2.InstallFailed(tid) || len(s2.All()) != 1 {
		t.Fatalf("%+v %v", got, ok)
	}
	s2.Put(spec(false)) // keeps flag
	if !s2.InstallFailed(tid) {
		t.Fatal("flag lost")
	}
	s2.Delete(tid)
	s3, _ := LoadState(p)
	if _, ok := s3.Get(tid); ok {
		t.Fatal("not deleted")
	}
}

func TestUpdateBackupFailureResumesBot(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	os.WriteFile(filepath.Join(app, "data.db"), []byte("bot-data"), 0o644)
	// Establish a rollback point first.
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	prevBefore := rd(t, filepath.Join(e.lay.PrevDir(tid), "index.js"))
	pmBefore := rd(t, e.lay.PrevManifestPath(tid))
	e.d.backup = func(a, p string) error { return errors.New("disco cheio") }
	starts := e.called("systemctl start")
	e.zip = mkZip(t, map[string]string{"index.js": "v3", "package.json": "{}"})
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"})
	if err == nil {
		t.Fatal("want error")
	}
	if e.called("systemctl start") != starts+1 {
		t.Fatal("bot not restarted")
	}
	if e.d.State.InstallFailed(tid) {
		t.Fatal("must not be install_failed")
	}
	if rd(t, filepath.Join(app, "data.db")) != "bot-data" || rd(t, filepath.Join(app, "index.js")) != "v2" {
		t.Fatal("app changed")
	}
	if rd(t, filepath.Join(e.lay.PrevDir(tid), "index.js")) != prevBefore || rd(t, e.lay.PrevManifestPath(tid)) != pmBefore {
		t.Fatal("rollback point damaged")
	}
	if st := e.statuses(); st[len(st)-1] == protocol.StatusInstallFailed {
		t.Fatalf("statuses %v", st)
	}
}

func TestCreateExistingRejected(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	n := len(e.fr.Calls)
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"})
	if err == nil || err.Error() != "Este bot já existe; use a atualização." {
		t.Fatalf("err %v", err)
	}
	if len(e.fr.Calls) != n {
		t.Fatalf("runner calls: %v", e.fr.Calls[n:])
	}
}

func TestRestoreKeepsData(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}", "v2only.js": "x"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		os.WriteFile(filepath.Join(app, n), []byte("new-"+n), 0o644)
	}
	if err := e.d.Restore(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	if rd(t, filepath.Join(app, "index.js")) != "v1" {
		t.Fatal("code")
	}
	if _, err := os.Stat(filepath.Join(app, "v2only.js")); err == nil {
		t.Fatal("v2only remains")
	}
	for _, n := range []string{"data.db", "data.db-wal", "data.db-shm"} {
		if rd(t, filepath.Join(app, n)) != "new-"+n {
			t.Fatalf("%s rolled back", n)
		}
	}
}

func TestRestoreAfterBotDeletedAndModifiedCode(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	e.zip = mkZip(t, map[string]string{"index.js": "v1", "package.json": "{}", "config.json": "orig"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"}); err != nil {
		t.Fatal(err)
	}
	app := e.lay.AppDir(tid)
	os.Remove(filepath.Join(app, "package.json"))
	os.WriteFile(filepath.Join(app, "config.json"), []byte("bot-edit"), 0o644)
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}", "config.json": "orig"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	if err := e.d.Restore(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	if rd(t, filepath.Join(app, "index.js")) != "v1" {
		t.Fatal("code not restored")
	}
	if rd(t, filepath.Join(app, "config.json")) != "bot-edit" {
		t.Fatal("bot data overwritten")
	}
}

func TestPrepareDeployBusyHasNoSideEffects(t *testing.T) {
	e := newDep(t, &FakeRunner{}, nil)
	d := e.d
	req := protocol.DeployReq{Spec: protocol.BotSpec{ID: "abcd1234", Name: "x", Language: protocol.LangNode, Entry: "index.js", MemoryMB: 128}, Mode: "create"}
	run, err := d.PrepareDeploy(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.PrepareDeploy(req); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	if _, ok := d.State.Get("abcd1234"); ok {
		t.Fatal("state touched by Prepare")
	}
	if len(e.events) != 0 || len(e.fr.Calls) != 0 {
		t.Fatal("Prepare had side effects")
	}
	_ = run // the lock is held until run is called
}

// goneRunner answers like systemd and shadow-utils do when the unit and user don't exist.
func goneRunner() *FakeRunner {
	fr := &FakeRunner{}
	fr.On("systemctl disable", "", errors.New("exit status 1: Failed to disable unit: Unit file litehost-bot-abcd1234.service does not exist."))
	fr.On("systemctl stop", "", errors.New("exit status 5: Failed to stop litehost-bot-abcd1234.service: Unit litehost-bot-abcd1234.service not loaded."))
	fr.On("userdel", "", errors.New("exit status 6: userdel: user 'lh-abcd1234' does not exist"))
	return fr
}

func TestDeleteIdempotentWhenNothingExists(t *testing.T) {
	e := newDep(t, goneRunner(), nil)
	// No state, no unit, no user, no env, no dirs (e.g. a create whose download failed).
	if err := e.d.Delete(context.Background(), tid); err != nil {
		t.Fatalf("delete of a bot that never got installed: %v", err)
	}
}

func TestDeleteTwice(t *testing.T) {
	fr := newRunning()
	e := newDep(t, fr, nil)
	create(t, e, true)
	if err := e.d.Delete(context.Background(), tid); err != nil {
		t.Fatal(err)
	}
	// The first delete removed everything; systemd and userdel now report "missing".
	fr.Set("systemctl disable", "", errors.New("exit status 1: Unit file litehost-bot-abcd1234.service does not exist."))
	fr.Set("systemctl stop", "", errors.New("exit status 5: Unit litehost-bot-abcd1234.service not loaded."))
	fr.Set("userdel", "", errors.New("exit status 6: userdel: user 'lh-abcd1234' does not exist"))
	if err := e.d.Delete(context.Background(), tid); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteKeepsRealErrors(t *testing.T) {
	fr := goneRunner()
	fr.Set("userdel", "", errors.New("exit status 8: userdel: user lh-abcd1234 is currently used by process 4242"))
	e := newDep(t, fr, nil)
	if err := e.d.Delete(context.Background(), tid); err == nil || !strings.Contains(err.Error(), "currently used") {
		t.Fatalf("want userdel error, got %v", err)
	}
}

func TestPrepareRestoreChecksSynchronously(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	if _, err := e.d.PrepareRestore(tid); err == nil || err.Error() != "Bot não encontrado." {
		t.Fatalf("unknown bot: %v", err)
	}
	create(t, e, true)
	if _, err := e.d.PrepareRestore(tid); err == nil || err.Error() != "Não há versão anterior para restaurar." {
		t.Fatalf("no prev: %v", err)
	}
	e.zip = mkZip(t, map[string]string{"index.js": "v2", "package.json": "{}"})
	if err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"}); err != nil {
		t.Fatal(err)
	}
	stops := e.called("systemctl stop")
	run, err := e.d.PrepareRestore(tid)
	if err != nil {
		t.Fatal(err)
	}
	if e.called("systemctl stop") != stops {
		t.Fatal("Prepare must not touch the bot")
	}
	if _, err := e.d.PrepareRestore(tid); !errors.Is(err, ErrBusy) {
		t.Fatalf("lock not held by Prepare: %v", err)
	}
	if err := run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rd(t, filepath.Join(e.lay.AppDir(tid), "index.js")) != "v1" {
		t.Fatal("not restored")
	}
	if _, err := e.d.PrepareRestore(tid); err != nil {
		t.Fatalf("lock not released by run: %v", err)
	}
}

func TestAppendInstallLog(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	e.d.AppendInstallLog(tid, "Erro: sem diretório") // bot dir missing: ignored
	if _, err := os.Stat(e.lay.BotDir(tid)); err == nil {
		t.Fatal("must not create the bot dir")
	}
	fr := newRunning()
	fr.OnStream("systemd-run", []string{"npm ERR! boom"}, errors.New("exit 1"))
	e = newDep(t, fr, nil)
	e.zip = mkZip(t, map[string]string{"index.js": "v1"})
	_ = e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "create"})
	e.d.AppendInstallLog(tid, "Erro: falha ao instalar as dependências")
	if got := rd(t, e.lay.InstallLogPath(tid)); got != "npm ERR! boom\nErro: falha ao instalar as dependências\n" {
		t.Fatalf("install.log %q", got)
	}
}

func TestUpdateStartsAFreshInstallLog(t *testing.T) {
	fr := newRunning()
	fr.OnStream("systemd-run", []string{"old install"}, nil)
	e := newDep(t, fr, nil)
	create(t, e, true)
	// The next update fails before installing (download error): the replay must not mix
	// the previous install's lines with the new error.
	e.d.Fetch = func(context.Context, string, string) (string, func(), error) { return "", nil, errors.New("HTTP 502") }
	err := e.d.Deploy(context.Background(), protocol.DeployReq{Spec: spec(true), Mode: "update"})
	if err == nil {
		t.Fatal("want error")
	}
	e.d.AppendInstallLog(tid, "Erro: "+err.Error())
	if got := rd(t, e.lay.InstallLogPath(tid)); strings.Contains(got, "old install") || !strings.HasPrefix(got, "Erro: ") {
		t.Fatalf("install.log %q", got)
	}
}

func TestPreviewUpdateCapsLists(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	n := previewListMax + 150
	var zipFiles []string
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("cache-%05d.json", i)
		os.WriteFile(filepath.Join(app, name), []byte("x"), 0o644)
		zipFiles = append(zipFiles, name)
	}
	r, err := e.d.PreviewUpdate(context.Background(), tid, zipFiles)
	if err != nil {
		t.Fatal(err)
	}
	if r.DataFileCount != n || r.ConflictCount != n || len(r.DataFiles) != previewListMax || len(r.Conflicts) != previewListMax {
		t.Fatalf("counts %d/%d lists %d/%d", r.DataFileCount, r.ConflictCount, len(r.DataFiles), len(r.Conflicts))
	}
	if r.Conflicts[0] != "cache-00000.json" {
		t.Fatalf("first %q", r.Conflicts[0])
	}
}

func TestCapListBytes(t *testing.T) {
	long := strings.Repeat("a", 4000)
	var in []string
	for i := 0; i < 200; i++ {
		in = append(in, long)
	}
	out := capList(in)
	size := 0
	for _, s := range out {
		size += len(s)
	}
	if size > previewListBytes || len(out) == 0 || len(out) == len(in) {
		t.Fatalf("%d entries, %d bytes", len(out), size)
	}
}

func TestDeployFetchesRequestedVersion(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	var gotVersion string
	inner := e.d.Fetch
	e.d.Fetch = func(ctx context.Context, id, versionID string) (string, func(), error) {
		gotVersion = versionID
		return inner(ctx, id, versionID)
	}
	create(t, e, true)
	if gotVersion != "" {
		t.Fatalf("create asked for version %q", gotVersion)
	}
	e.zip = mkZip(t, map[string]string{"index.js": "v1", "package.json": "{}"})
	req := protocol.DeployReq{Spec: spec(true), Mode: "update", VersionID: "0123456789abcdef"}
	if err := e.d.Deploy(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if gotVersion != "0123456789abcdef" {
		t.Fatalf("update fetched version %q", gotVersion)
	}
}
