package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"litehost/internal/protocol"
)

const testID = "abcd1234"
const testUnit = "litehost-bot-abcd1234.service"

func newSys(f *FakeRunner) *System { return &System{R: f, Lay: DefaultLayout} }

func TestStartUnitResetsFailedFirst(t *testing.T) {
	f := &FakeRunner{}
	if err := newSys(f).StartUnit(testID); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl reset-failed " + testUnit,
		"systemctl enable " + testUnit,
		"systemctl start " + testUnit,
	}
	if !reflect.DeepEqual(f.Calls, want) {
		t.Fatalf("calls = %v, want %v", f.Calls, want)
	}
}

func TestRestartUnit(t *testing.T) {
	f := &FakeRunner{}
	if err := newSys(f).RestartUnit(testID); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl reset-failed " + testUnit, "systemctl restart " + testUnit}
	if !reflect.DeepEqual(f.Calls, want) {
		t.Fatalf("calls = %v", f.Calls)
	}
}

func TestStopUnitStopsEvenIfDisableFails(t *testing.T) {
	f := (&FakeRunner{}).On("systemctl disable", "", errors.New("exit status 1: Unit file litehost-bot-abcd1234.service does not exist."))
	err := newSys(f).StopUnit(testID)
	if len(f.Calls) != 2 || f.Calls[1] != "systemctl stop "+testUnit {
		t.Fatalf("calls = %v", f.Calls)
	}
	if err != nil {
		t.Fatalf("disable failure alone must not fail stop: %v", err)
	}
	f = (&FakeRunner{}).On("systemctl stop", "boom", errors.New("exit 5"))
	if err := newSys(f).StopUnit(testID); err == nil {
		t.Fatal("stop failure must be returned")
	}
}

func TestMapStatus(t *testing.T) {
	cases := []struct {
		a, s string
		want protocol.BotStatus
	}{
		{"active", "running", protocol.StatusRunning},
		{"activating", "auto-restart", protocol.StatusRestarting},
		{"activating", "start", protocol.StatusRunning},
		{"failed", "failed", protocol.StatusFailed},
		{"inactive", "dead", protocol.StatusStopped},
		{"deactivating", "stop-sigterm", protocol.StatusStopped},
	}
	for _, c := range cases {
		if got := MapStatus(c.a, c.s); got != c.want {
			t.Errorf("MapStatus(%q,%q)=%q want %q", c.a, c.s, got, c.want)
		}
	}
}

func TestUnitStatusParsesTwoLines(t *testing.T) {
	f := (&FakeRunner{}).On("systemctl show", "activating\r\nauto-restart\r\n", nil)
	st, err := newSys(f).UnitStatus(testID)
	if err != nil || st != protocol.StatusRestarting {
		t.Fatalf("st=%q err=%v", st, err)
	}
	if f.Calls[0] != "systemctl show -p ActiveState -p SubState --value "+testUnit {
		t.Fatalf("call = %q", f.Calls[0])
	}
	f = (&FakeRunner{}).On("systemctl show", "active\n", nil)
	if _, err := newSys(f).UnitStatus(testID); err == nil {
		t.Fatal("malformed output must error")
	}
	f = (&FakeRunner{}).On("systemctl show", "", errors.New("x"))
	if _, err := newSys(f).UnitStatus(testID); err == nil {
		t.Fatal("runner error must propagate")
	}
}

func TestEnsureUserIdempotent(t *testing.T) {
	f := &FakeRunner{} // id -u succeeds
	if err := newSys(f).EnsureUser(testID); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) != 1 || f.Calls[0] != "id -u lh-"+testID {
		t.Fatalf("calls = %v", f.Calls)
	}
}

func TestEnsureUserCreates(t *testing.T) {
	f := (&FakeRunner{}).On("id -u", "", errors.New("exit 1"))
	if err := newSys(f).EnsureUser(testID); err != nil {
		t.Fatal(err)
	}
	want := "useradd --system --no-create-home --home-dir /var/lib/litehost/bots/abcd1234/home --shell /usr/sbin/nologin lh-abcd1234"
	if len(f.Calls) != 2 || f.Calls[1] != want {
		t.Fatalf("calls = %v", f.Calls)
	}
}

func TestDeleteUserChownDaemonReload(t *testing.T) {
	f := &FakeRunner{}
	s := newSys(f)
	if err := s.DeleteUser(testID); err != nil {
		t.Fatal(err)
	}
	if err := s.Chown(testID, "/var/lib/litehost/bots/abcd1234/app"); err != nil {
		t.Fatal(err)
	}
	if err := s.DaemonReload(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"userdel lh-abcd1234",
		"chown -R -h -P lh-abcd1234:lh-abcd1234 /var/lib/litehost/bots/abcd1234/app",
		"systemctl daemon-reload",
	}
	if !reflect.DeepEqual(f.Calls, want) {
		t.Fatalf("calls = %v", f.Calls)
	}
}

func TestInvalidIDNeverRunsCommands(t *testing.T) {
	f := &FakeRunner{}
	s := newSys(f)
	bad := "../x; rm -rf"
	errs := []error{
		s.EnsureUser(bad), s.DeleteUser(bad), s.Chown(bad, "/tmp"),
		s.StartUnit(bad), s.StopUnit(bad), s.RestartUnit(bad),
	}
	_, e := s.UnitStatus(bad)
	errs = append(errs, e)
	_, e = InstallArgv(protocol.BotSpec{ID: bad, Language: protocol.LangNode}, DefaultLayout)
	errs = append(errs, e)
	for i, e := range errs {
		if e == nil {
			t.Errorf("op %d accepted invalid id", i)
		}
	}
	if len(f.Calls) != 0 {
		t.Fatalf("commands ran: %v", f.Calls)
	}
}

func TestInstallArgvNode(t *testing.T) {
	argv, err := InstallArgv(protocol.BotSpec{ID: testID, Language: protocol.LangNode}, DefaultLayout)
	if err != nil {
		t.Fatal(err)
	}
	if argv[0] != "systemd-run" {
		t.Fatalf("argv[0] = %q", argv[0])
	}
	for _, w := range []string{
		"--uid=lh-abcd1234", "--gid=lh-abcd1234",
		"--working-directory=/var/lib/litehost/bots/abcd1234/app",
		"--setenv=HOME=/var/lib/litehost/bots/abcd1234/home",
		"MemoryMax=768M", "MemorySwapMax=1536M", "RuntimeMaxSec=1200",
	} {
		if !contains(argv, w) {
			t.Errorf("missing %q in %v", w, argv)
		}
	}
	if !strings.Contains(argv[len(argv)-1], "npm ci --omit=dev") {
		t.Fatalf("script = %q", argv[len(argv)-1])
	}
	if argv[len(argv)-4] != "--" || argv[len(argv)-3] != "/bin/sh" || argv[len(argv)-2] != "-c" {
		t.Fatalf("tail = %v", argv[len(argv)-4:])
	}
}

func TestInstallArgvPython(t *testing.T) {
	argv, err := InstallArgv(protocol.BotSpec{ID: testID, Language: protocol.LangPython}, DefaultLayout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(argv[len(argv)-1], "python3 -m venv .venv") {
		t.Fatalf("script = %q", argv[len(argv)-1])
	}
}

func TestInstallArgvUnknownLanguage(t *testing.T) {
	if _, err := InstallArgv(protocol.BotSpec{ID: testID, Language: "ruby"}, DefaultLayout); err == nil {
		t.Fatal("want error")
	}
}

func TestExecRunnerErrorCarriesOutput(t *testing.T) {
	var r Runner = ExecRunner{}
	_, err := r.Run(context.Background(), "definitely-not-a-real-binary-xyz")
	if err == nil {
		t.Fatal("want error")
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestInstallArgvHardened(t *testing.T) {
	argv, err := InstallArgv(protocol.BotSpec{ID: testID, Language: protocol.LangNode}, DefaultLayout)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, "\x00")
	for _, w := range []string{
		"NoNewPrivileges=yes", "PrivateTmp=yes", "ProtectSystem=strict", "ProtectHome=yes",
		"ReadWritePaths=/var/lib/litehost/bots/abcd1234/app /var/lib/litehost/bots/abcd1234/home",
	} {
		if !strings.Contains(joined, "-p\x00"+w+"\x00") {
			t.Errorf("missing -p %q in %q", w, argv)
		}
	}
	if argv[len(argv)-4] != "--" {
		t.Fatalf("properties must come before --: %v", argv)
	}
}

func TestSystemCommandsHaveDeadline(t *testing.T) {
	f := (&FakeRunner{}).On("systemctl show -p Id", "", nil).On("systemctl show", "active\nrunning\n", nil)
	s := newSys(f)
	_ = s.EnsureUser(testID)
	_ = s.DeleteUser(testID)
	_ = s.Chown(testID, "/x")
	_ = s.DaemonReload()
	_ = s.StartUnit(testID)
	_ = s.StopUnit(testID)
	_ = s.RestartUnit(testID)
	_, _ = s.UnitStatus(testID)
	_, _ = s.UnitStatuses([]string{testID})
	if len(f.Calls) < 10 {
		t.Fatalf("calls %v", f.Calls)
	}
	if len(f.Unbounded) != 0 {
		t.Fatalf("commands without a timeout (a hung systemctl would hold the bot's lock forever): %v", f.Unbounded)
	}
}

// A unit systemd has never loaded (a bot's first start) makes reset-failed exit 1 with
// "not loaded"; that is not a failure to start.
func TestStartAndRestartIgnoreResetFailedOnUnloadedUnit(t *testing.T) {
	notLoaded := errors.New("exit status 1: Failed to reset failed state of unit " + testUnit + ": Unit " + testUnit + " not loaded.")
	f := (&FakeRunner{}).On("systemctl reset-failed", "", notLoaded)
	if err := newSys(f).StartUnit(testID); err != nil {
		t.Fatalf("StartUnit: %v", err)
	}
	if want := []string{"systemctl reset-failed " + testUnit, "systemctl enable " + testUnit, "systemctl start " + testUnit}; !reflect.DeepEqual(f.Calls, want) {
		t.Fatalf("calls = %v", f.Calls)
	}
	f = (&FakeRunner{}).On("systemctl reset-failed", "", notLoaded)
	if err := newSys(f).RestartUnit(testID); err != nil {
		t.Fatalf("RestartUnit: %v", err)
	}
	f = (&FakeRunner{}).On("systemctl reset-failed", "", errors.New("exit status 1: Access denied"))
	if err := newSys(f).StartUnit(testID); err == nil {
		t.Fatal("a real reset-failed error must still fail StartUnit")
	}
}
