//go:build linux

package agent

import (
	"bytes"
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"litehost/internal/protocol"
)

// A FIFO the bot planted is listed as "other" and refused by read and download without
// ever blocking in open(2) (which would hang the agent with no writer on the other end).
func TestFSFifoNeverOpened(t *testing.T) {
	fe := newFS(t)
	if err := syscall.Mkfifo(filepath.Join(fe.app, "config.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		out, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpList, Path: "."})
		if err != nil {
			t.Errorf("list: %v", err)
			return
		}
		ents := out.(protocol.FSListResp).Entries
		if len(ents) != 1 || !ents[0].Other || ents[0].Dir || ents[0].Size != 0 {
			t.Errorf("fifo listed as %+v", ents)
		}
		if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "config.json"}); err != errFSNotFile {
			t.Errorf("read of a fifo: %v", err)
		}
		var buf bytes.Buffer
		if err := fe.d.GetFile(context.Background(), tid, "config.json", &buf); err != errFSNotFile || buf.Len() != 0 {
			t.Errorf("download of a fifo: %v (%d bytes)", err, buf.Len())
		}
		if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpList, Path: "config.json"}); err == nil {
			t.Error("listing a fifo as a dir succeeded")
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a file op blocked on the fifo")
	}
}
