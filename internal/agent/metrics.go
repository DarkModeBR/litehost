package agent

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"litehost/internal/protocol"
)

// ParseMeminfo reads /proc/meminfo and returns the four values in kB.
func ParseMeminfo(r io.Reader) (memTotalKB, memAvailKB, swapTotalKB, swapFreeKB uint64, err error) {
	want := map[string]*uint64{
		"MemTotal:": &memTotalKB, "MemAvailable:": &memAvailKB,
		"SwapTotal:": &swapTotalKB, "SwapFree:": &swapFreeKB,
	}
	seen := 0
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		p, ok := want[f[0]]
		if !ok {
			continue
		}
		v, perr := strconv.ParseUint(f[1], 10, 64)
		if perr != nil {
			return 0, 0, 0, 0, fmt.Errorf("meminfo %s: %w", f[0], perr)
		}
		*p = v
		delete(want, f[0])
		seen++
	}
	if err := sc.Err(); err != nil {
		return 0, 0, 0, 0, err
	}
	if seen != 4 {
		return 0, 0, 0, 0, fmt.Errorf("meminfo: missing fields")
	}
	return
}

// ParseProcStat reads the aggregate "cpu " line of /proc/stat.
// idle includes iowait.
func ParseProcStat(r io.Reader) (idle, total uint64, err error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		for i, s := range f[1:] {
			v, perr := strconv.ParseUint(s, 10, 64)
			if perr != nil {
				return 0, 0, fmt.Errorf("stat: %w", perr)
			}
			total += v
			if i == 3 || i == 4 { // idle, iowait
				idle += v
			}
		}
		return idle, total, nil
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	return 0, 0, fmt.Errorf("stat: no cpu line")
}

// ParseCPUStatUsec returns usage_usec from a cgroup v2 cpu.stat file.
func ParseCPUStatUsec(r io.Reader) (uint64, error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && f[0] == "usage_usec" {
			return strconv.ParseUint(f[1], 10, 64)
		}
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("cpu.stat: no usage_usec")
}

type botSample struct {
	usec uint64
	at   time.Time
}

// Collector samples machine and per-bot metrics. Safe for concurrent use.
type Collector struct {
	ProcRoot   string // /proc
	CgroupRoot string // /sys/fs/cgroup
	DiskPath   string
	Bots       func() []string

	mu        sync.Mutex
	havePrev  bool
	prevIdle  uint64
	prevTotal uint64
	prevBots  map[string]botSample
}

func readFile(path string) (io.ReadCloser, error) { return os.Open(path) }

// Sample takes one measurement. CPU percentages are 0 on the first sample.
func (c *Collector) Sample(now time.Time) (protocol.Metrics, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var m protocol.Metrics
	m.Bots = []protocol.BotMetrics{}

	f, err := readFile(filepath.Join(c.ProcRoot, "meminfo"))
	if err != nil {
		return m, err
	}
	mt, ma, st, sf, err := ParseMeminfo(f)
	f.Close()
	if err != nil {
		return m, err
	}
	m.Node.MemTotalMB = int(mt / 1024)
	if mt >= ma {
		m.Node.MemUsedMB = int((mt - ma) / 1024)
	}
	m.Node.SwapTotalMB = int(st / 1024)
	if st >= sf {
		m.Node.SwapUsedMB = int((st - sf) / 1024)
	}

	f, err = readFile(filepath.Join(c.ProcRoot, "stat"))
	if err != nil {
		return m, err
	}
	idle, total, err := ParseProcStat(f)
	f.Close()
	if err != nil {
		return m, err
	}
	if c.havePrev && total > c.prevTotal && idle >= c.prevIdle {
		dt := float64(total - c.prevTotal)
		di := float64(idle - c.prevIdle)
		m.Node.CPUPercent = (dt - di) / dt * 100
	}
	c.havePrev, c.prevIdle, c.prevTotal = true, idle, total
	m.Node.DiskTotalGB, m.Node.DiskUsedGB = diskUsage(c.DiskPath)

	next := map[string]botSample{}
	if c.Bots != nil {
		for _, id := range c.Bots() {
			if !protocol.ValidBotID(id) {
				continue
			}
			dir := filepath.Join(c.CgroupRoot, "system.slice", "litehost-bot-"+id+".service")
			memRaw, err := os.ReadFile(filepath.Join(dir, "memory.current"))
			if err != nil {
				continue
			}
			mem, err := strconv.ParseUint(strings.TrimSpace(string(memRaw)), 10, 64)
			if err != nil {
				continue
			}
			cf, err := readFile(filepath.Join(dir, "cpu.stat"))
			if err != nil {
				continue
			}
			usec, err := ParseCPUStatUsec(cf)
			cf.Close()
			if err != nil {
				continue
			}
			bm := protocol.BotMetrics{BotID: id, MemBytes: mem}
			if prev, ok := c.prevBots[id]; ok && usec >= prev.usec {
				if wall := now.Sub(prev.at).Microseconds(); wall > 0 {
					bm.CPUPercent = float64(usec-prev.usec) / float64(wall) * 100
				}
			}
			next[id] = botSample{usec, now}
			m.Bots = append(m.Bots, bm)
		}
	}
	c.prevBots = next
	return m, nil
}
