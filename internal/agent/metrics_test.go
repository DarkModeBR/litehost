package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseMeminfo(t *testing.T) {
	in := "MemTotal: 1004532 kB\nMemAvailable: 512000 kB\nSwapTotal: 2097148 kB\nSwapFree: 2000000 kB\n"
	mt, ma, st, sf, err := ParseMeminfo(strings.NewReader(in))
	if err != nil || mt != 1004532 || ma != 512000 || st != 2097148 || sf != 2000000 {
		t.Fatalf("got %d %d %d %d %v", mt, ma, st, sf, err)
	}
	if _, _, _, _, err := ParseMeminfo(strings.NewReader("MemTotal: 1 kB\n")); err == nil {
		t.Fatal("expected error for missing fields")
	}
}

func TestParseProcStat(t *testing.T) {
	idle, total, err := ParseProcStat(strings.NewReader("cpu  100 0 50 800 50 0 0 0 0 0\ncpu0 1 1 1 1 1\n"))
	if err != nil || idle != 850 || total != 1000 {
		t.Fatalf("got %d %d %v", idle, total, err)
	}
	if _, _, err := ParseProcStat(strings.NewReader("intr 1\n")); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseCPUStatUsec(t *testing.T) {
	v, err := ParseCPUStatUsec(strings.NewReader("usage_usec 123\nuser_usec 100\n"))
	if err != nil || v != 123 {
		t.Fatalf("got %d %v", v, err)
	}
	if _, err := ParseCPUStatUsec(strings.NewReader("user_usec 1\n")); err == nil {
		t.Fatal("expected error")
	}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorCPUPercent(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	id := "abcd1234"
	cgDir := filepath.Join(cg, "system.slice", "litehost-bot-"+id+".service")
	writeFile(t, filepath.Join(proc, "meminfo"), "MemTotal: 1048576 kB\nMemAvailable: 524288 kB\nSwapTotal: 2097152 kB\nSwapFree: 1048576 kB\n")
	writeFile(t, filepath.Join(proc, "stat"), "cpu  100 0 50 800 50 0 0 0 0 0\n")
	writeFile(t, filepath.Join(cgDir, "memory.current"), "52428800\n")
	writeFile(t, filepath.Join(cgDir, "cpu.stat"), "usage_usec 1000000\n")
	c := &Collector{ProcRoot: proc, CgroupRoot: cg, DiskPath: proc, Bots: func() []string { return []string{id, "../bad", "missing1"} }}
	t0 := time.Unix(1000, 0)
	m, err := c.Sample(t0)
	if err != nil {
		t.Fatal(err)
	}
	if m.Node.MemTotalMB != 1024 || m.Node.MemUsedMB != 512 || m.Node.SwapTotalMB != 2048 || m.Node.SwapUsedMB != 1024 {
		t.Fatalf("node %+v", m.Node)
	}
	if m.Node.CPUPercent != 0 || len(m.Bots) != 1 || m.Bots[0].CPUPercent != 0 {
		t.Fatalf("first sample %+v", m)
	}
	writeFile(t, filepath.Join(proc, "stat"), "cpu  200 0 100 1100 50 0 0 0 0 0\n")
	writeFile(t, filepath.Join(cgDir, "cpu.stat"), "usage_usec 3500000\n")
	m, err = c.Sample(t0.Add(5 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Bots) != 1 || m.Bots[0].BotID != id || m.Bots[0].MemBytes != 52428800 || m.Bots[0].CPUPercent != 50.0 {
		t.Fatalf("bots %+v", m.Bots)
	}
	// idle +300 (800+50 -> 1100+50), total: 1000 -> 1450 => busy 150/450
	if got := m.Node.CPUPercent; got < 33.3 || got > 33.4 {
		t.Fatalf("node cpu %v", got)
	}
}
