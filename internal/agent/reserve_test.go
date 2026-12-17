package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeDisk is a disk of total bytes that starts with free bytes free; every byte the put has
// written so far (the size of the .part file) is taken from it.
type fakeDisk struct {
	total, free uint64
	part        func() string // the .part file being written
	calls       atomic.Int32
}

func (d *fakeDisk) stat(string) (uint64, uint64, error) {
	d.calls.Add(1)
	used := uint64(0)
	if fi, err := os.Stat(d.part()); err == nil {
		used = uint64(fi.Size())
	}
	return d.free - min(used, d.free), d.total, nil
}

func TestHolderReserve(t *testing.T) {
	for _, c := range []struct{ total, want uint64 }{
		{0, 1 << 30}, {5 << 30, 1 << 30}, {10 << 30, 1 << 30}, {50 << 30, 5 << 30}, {200 << 30, 20 << 30},
	} {
		if got := holderReserve(c.total); got != c.want {
			t.Fatalf("holderReserve(%d) = %d, want %d", c.total, got, c.want)
		}
	}
}

// A store-put stops before the holder's free space drops below max(1 GB, 10% of the disk) —
// checked while writing, not only at the start — and leaves nothing behind; a put that fits
// is untouched.
func TestBackupStorePutKeepsReserve(t *testing.T) {
	s := newStore(t)
	disk := &fakeDisk{total: 50 << 30}
	disk.part = func() string { return filepath.Join(s.Dir, tid, bid1+".zip.part") }
	s.diskStat = disk.stat
	reserve := holderReserve(disk.total)

	// Already below the reserve: refused before anything is written.
	disk.free = reserve - 1
	if _, err := s.Put(tid, bid1, strings.NewReader("x")); err == nil || err != errBackupReserve {
		t.Fatalf("below reserve at start: %v", err)
	}
	if got := storeFiles(t, s, tid); len(got) != 0 {
		t.Fatalf("files = %v", got)
	}

	// 20 MB free above the reserve, a 64 MB backup: stopped in the middle.
	disk.free = reserve + 20<<20
	n, err := s.Put(tid, bid1, bytes.NewReader(make([]byte, 64<<20)))
	if err != errBackupReserve {
		t.Fatalf("err = %v (n=%d)", err, n)
	}
	if n > 20<<20 {
		t.Fatalf("wrote %d bytes, past the reserve", n)
	}
	if got := storeFiles(t, s, tid); len(got) != 0 {
		t.Fatalf("partial file left: %v", got)
	}
	if disk.calls.Load() < 3 {
		t.Fatalf("free space checked only %d times", disk.calls.Load())
	}

	// A backup that fits is stored.
	if _, err := s.Put(tid, bid2, bytes.NewReader(make([]byte, 10<<20))); err != nil {
		t.Fatal(err)
	}
	if got := storeFiles(t, s, tid); len(got) != 1 || got[0] != bid2+".zip" {
		t.Fatalf("files = %v", got)
	}
}

func TestPanelPutKeepsReserve(t *testing.T) {
	s := &PanelStore{Dir: filepath.Join(t.TempDir(), "panel")}
	const name = "20261217-040000"
	disk := &fakeDisk{total: 8 << 30}
	disk.part = func() string { return s.part(name) }
	s.diskStat = disk.stat
	disk.free = holderReserve(disk.total) + 4<<20
	if _, err := s.Put(name, bytes.NewReader(make([]byte, 32<<20))); err != errBackupReserve {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(s.part(name)); !os.IsNotExist(err) {
		t.Fatalf("partial file left: %v", err)
	}
}
