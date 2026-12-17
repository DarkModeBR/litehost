package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// fsEnv is a deployed bot whose file ops record, by open handle, what they give to the bot's
// user. chownErr makes that step fail.
type fsEnv struct {
	*depEnv
	app string

	mu       sync.Mutex
	chowned  []os.FileInfo // what each handle given to the bot was (its own Stat)
	chownErr error
}

func newFS(t *testing.T) *fsEnv {
	t.Helper()
	e := newDep(t, newRunning(), nil)
	create(t, e, false)
	fe := &fsEnv{depEnv: e, app: e.lay.AppDir(tid)}
	e.d.chownFile = func(f *os.File, botID string) error {
		if botID != tid {
			t.Errorf("chown for bot %q", botID)
		}
		fi, err := f.Stat() // a live handle, not a path
		if err != nil {
			t.Errorf("chown on a closed handle: %v", err)
			return err
		}
		fe.mu.Lock()
		defer fe.mu.Unlock()
		fe.chowned = append(fe.chowned, fi)
		return fe.chownErr
	}
	return fe
}

func (fe *fsEnv) fs(t *testing.T, req protocol.FSReq) (any, error) {
	t.Helper()
	if req.BotID == "" {
		req.BotID = tid
	}
	return fe.d.FS(context.Background(), req)
}

func (fe *fsEnv) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(fe.app, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gaveToBot reports whether the file or dir now at rel is one whose open handle was given
// to the bot's user (the very same inode, not just the same name).
func (fe *fsEnv) gaveToBot(t *testing.T, rel string) bool {
	t.Helper()
	fi, err := os.Stat(filepath.Join(fe.app, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	fe.mu.Lock()
	defer fe.mu.Unlock()
	for _, c := range fe.chowned {
		if os.SameFile(c, fi) {
			return true
		}
	}
	return false
}

// snapshot lists every path under dir with its content (files) or "/" (dirs).
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if fi.IsDir() {
			out[rel] = "/"
		} else if fi.Mode()&os.ModeSymlink == 0 {
			b, _ := os.ReadFile(p)
			out[rel] = string(b)
		} else {
			out[rel] = "->"
		}
		return nil
	})
	return out
}

func TestFSRejectsEscapes(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "index.js", "v1")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "passwd"), []byte("root:x:0:0"), 0o644); err != nil {
		t.Fatal(err)
	}
	hasLink := os.Symlink(outside, filepath.Join(fe.app, "link")) == nil
	if !hasLink && runtime.GOOS != "windows" {
		t.Fatal("symlink failed")
	}
	t.Logf("symlink escape cases: %v", hasLink)
	beforeOut := snapshot(t, outside)
	beforeApp := snapshot(t, fe.app)

	bad := []string{"../x", "../../etc/passwd", "a/../../x", "/etc/passwd", "/", "..", "a/..\x00b"}
	if runtime.GOOS == "windows" {
		bad = append(bad, `C:\Windows\win.ini`, `..\x`)
	}
	if hasLink {
		bad = append(bad, "link/passwd", "link/novo", "link/sub/x")
	}
	for _, p := range bad {
		for _, req := range []protocol.FSReq{
			{Op: protocol.FSOpList, Path: p},
			{Op: protocol.FSOpRead, Path: p},
			{Op: protocol.FSOpWrite, Path: p, Content: "pwned"},
			{Op: protocol.FSOpMkdir, Path: p},
			{Op: protocol.FSOpDelete, Path: p},
			{Op: protocol.FSOpRename, Path: p, NewPath: "moved"},
			{Op: protocol.FSOpRename, Path: "index.js", NewPath: p},
		} {
			if _, err := fe.fs(t, req); err == nil {
				t.Errorf("%s %q (→ %q) accepted", req.Op, p, req.NewPath)
			}
		}
		if err := fe.d.GetFile(context.Background(), tid, p, io.Discard); err == nil {
			t.Errorf("file-get %q accepted", p)
		}
		if err := fe.d.PutFile(context.Background(), tid, p, strings.NewReader("pwned")); err == nil {
			t.Errorf("file-put %q accepted", p)
		}
	}
	// The root itself can't be deleted, renamed, written or made.
	for _, req := range []protocol.FSReq{
		{Op: protocol.FSOpDelete, Path: ""}, {Op: protocol.FSOpDelete, Path: "."},
		{Op: protocol.FSOpRename, Path: ".", NewPath: "x"}, {Op: protocol.FSOpRename, Path: "index.js", NewPath: ""},
		{Op: protocol.FSOpWrite, Path: "", Content: "x"}, {Op: protocol.FSOpMkdir, Path: "."},
	} {
		if _, err := fe.fs(t, req); err == nil {
			t.Errorf("%s %q accepted on the root", req.Op, req.Path)
		}
	}
	// An unknown op, an invalid bot and a bot that is not here.
	if _, err := fe.fs(t, protocol.FSReq{Op: "chmod", Path: "index.js"}); err == nil {
		t.Error("unknown op accepted")
	}
	if _, err := fe.fs(t, protocol.FSReq{BotID: "../etc", Op: protocol.FSOpList}); err == nil {
		t.Error("invalid bot accepted")
	}
	if _, err := fe.fs(t, protocol.FSReq{BotID: "zzzz9999", Op: protocol.FSOpList}); err == nil || err.Error() != errNoBot.Error() {
		t.Errorf("unknown bot: %v", err)
	}

	if got := snapshot(t, outside); !mapsEqual(got, beforeOut) {
		t.Fatalf("outside changed: %v → %v", beforeOut, got)
	}
	if got := snapshot(t, fe.app); !mapsEqual(got, beforeApp) {
		t.Fatalf("app changed: %v → %v", beforeApp, got)
	}
	if hasLink { // the link itself is listed, marked, and not followed out of app/
		res, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpList})
		if err != nil {
			t.Fatal(err)
		}
		var link *protocol.FSEntry
		for _, en := range res.(protocol.FSListResp).Entries {
			if en.Name == "link" {
				link = &en
			}
		}
		if link == nil || !link.Link || link.Dir || link.Size != 0 {
			t.Fatalf("link entry: %+v", link)
		}
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestFSWriteConflict(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "config.json", `{"a":1}`)
	res, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "config.json"})
	if err != nil {
		t.Fatal(err)
	}
	rd := res.(protocol.FSReadResp)
	if rd.Content != `{"a":1}` || rd.Size != 7 || rd.Mtime == 0 {
		t.Fatalf("read: %+v", rd)
	}

	// The bot rewrites the file after the editor opened it.
	later := time.UnixMilli(rd.Mtime).Add(3 * time.Second)
	fe.write(t, "config.json", `{"a":2}`)
	os.Chtimes(filepath.Join(fe.app, "config.json"), later, later)
	_, err = fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "config.json", Content: `{"a":3}`, ExpectMtime: rd.Mtime})
	if err == nil || err.Error() != protocol.FSConflict {
		t.Fatalf("stale write: %v", err)
	}
	if got := rdFile(t, fe.app, "config.json"); got != `{"a":2}` {
		t.Fatalf("stale write changed the file: %q", got)
	}

	// With the current mtime it saves, keeps the mode and returns the new mtime.
	res, err = fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "config.json"})
	if err != nil {
		t.Fatal(err)
	}
	cur := res.(protocol.FSReadResp)
	res, err = fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "config.json", Content: "{\n  \"a\": 3\n}\n", ExpectMtime: cur.Mtime})
	if err != nil {
		t.Fatal(err)
	}
	wr := res.(protocol.FSWriteResp)
	fi, _ := os.Stat(filepath.Join(fe.app, "config.json"))
	if wr.Mtime != fi.ModTime().UnixMilli() {
		t.Fatalf("write mtime %d, file %d", wr.Mtime, fi.ModTime().UnixMilli())
	}
	if got := rdFile(t, fe.app, "config.json"); got != "{\n  \"a\": 3\n}\n" {
		t.Fatalf("saved %q", got)
	}
	if !fe.gaveToBot(t, "config.json") {
		t.Fatal("saved file not given to the bot through its handle")
	}
	if leftovers(t, fe.app) != nil {
		t.Fatalf("temp files left: %v", leftovers(t, fe.app))
	}

	// Creating (ExpectMtime 0) refuses an existing file; a file deleted meanwhile is a conflict.
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "config.json", Content: "x"}); err == nil || err.Error() == protocol.FSConflict {
		t.Fatalf("create over existing: %v", err)
	}
	os.Remove(filepath.Join(fe.app, "config.json"))
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "config.json", Content: "x", ExpectMtime: wr.Mtime}); err == nil || err.Error() != protocol.FSConflict {
		t.Fatalf("write to a deleted file: %v", err)
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "novo/a.txt", Content: "x"}); err == nil {
		t.Fatal("write into a missing dir accepted")
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "notas.txt", Content: "olá"}); err != nil {
		t.Fatal(err)
	}
	if got := rdFile(t, fe.app, "notas.txt"); got != "olá" {
		t.Fatalf("created %q", got)
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "big.txt", Content: strings.Repeat("a", protocol.MaxFSRead+1)}); err == nil {
		t.Fatal("write over 1 MB accepted")
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(fe.app, "notas.txt"))
		if fi.Mode().Perm() != 0o644 {
			t.Fatalf("new file mode %v", fi.Mode().Perm())
		}
		os.Chmod(filepath.Join(fe.app, "notas.txt"), 0o600)
		fi, _ = os.Stat(filepath.Join(fe.app, "notas.txt"))
		if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "notas.txt", Content: "b", ExpectMtime: fi.ModTime().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(filepath.Join(fe.app, "notas.txt")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("edited file mode %v, want the original 0600", fi.Mode().Perm())
		}
	}
}

func rdFile(t *testing.T, dir, rel string) string {
	t.Helper()
	return rd(t, filepath.Join(dir, filepath.FromSlash(rel)))
}

// leftovers lists temp files the file manager left in dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && strings.HasPrefix(fi.Name(), fsTempPrefix) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestFSReadBinaryRefused(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "data.db", "SQLite format 3\x00\x10\x00")
	fe.write(t, "img.bin", "\xff\xfe\xfa")
	fe.write(t, "big.log", strings.Repeat("x", protocol.MaxFSRead+1))
	fe.write(t, "ok.md", "# Olá\n")
	for _, p := range []string{"data.db", "img.bin"} {
		if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: p}); err == nil || err.Error() != "Arquivo binário: use Baixar." {
			t.Errorf("read %s: %v", p, err)
		}
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "big.log"}); err == nil || !strings.Contains(err.Error(), "1 MB") {
		t.Errorf("read big: %v", err)
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "."}); err == nil {
		t.Error("read of a dir accepted")
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "nada.txt"}); err == nil || err.Error() != "Arquivo ou pasta não encontrado." {
		t.Errorf("missing: %v", err)
	}
	res, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRead, Path: "./ok.md"})
	if err != nil || res.(protocol.FSReadResp).Content != "# Olá\n" {
		t.Fatalf("read ok.md: %+v %v", res, err)
	}
}

func TestFSListSortedAndTruncated(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "b.txt", "bb")
	fe.write(t, "A.txt", "a")
	fe.write(t, "zeta/x.txt", "x")
	fe.write(t, "Alpha/y.txt", "y")
	fe.write(t, "data/sub/z.txt", "z")
	res, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpList, Path: ""})
	if err != nil {
		t.Fatal(err)
	}
	l := res.(protocol.FSListResp)
	var names []string
	for _, en := range l.Entries {
		names = append(names, en.Name)
	}
	// create() deployed index.js and package.json
	want := []string{"Alpha", "data", "zeta", "A.txt", "b.txt", "index.js", "package.json"}
	if !slices.Equal(names, want) || l.Truncated {
		t.Fatalf("list = %v (truncated %v), want %v", names, l.Truncated, want)
	}
	for _, en := range l.Entries {
		if en.Name == "b.txt" && (en.Size != 2 || en.Dir || en.Mtime == 0) {
			t.Fatalf("b.txt entry %+v", en)
		}
		if en.Name == "data" && !en.Dir {
			t.Fatalf("data entry %+v", en)
		}
	}
	res, err = fe.fs(t, protocol.FSReq{Op: protocol.FSOpList, Path: "data/"})
	if err != nil || len(res.(protocol.FSListResp).Entries) != 1 || res.(protocol.FSListResp).Entries[0].Name != "sub" {
		t.Fatalf("list data/: %+v %v", res, err)
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpList, Path: "b.txt"}); err == nil {
		t.Fatal("list of a file accepted")
	}

	big := filepath.Join(fe.app, "many")
	os.Mkdir(big, 0o755)
	for i := range protocol.MaxFSList + 3 {
		if err := os.WriteFile(filepath.Join(big, fmt.Sprintf("f%05d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Mkdir(filepath.Join(big, "zz-dir"), 0o755)
	res, err = fe.fs(t, protocol.FSReq{Op: protocol.FSOpList, Path: "many"})
	if err != nil {
		t.Fatal(err)
	}
	l = res.(protocol.FSListResp)
	if len(l.Entries) != protocol.MaxFSList || !l.Truncated {
		t.Fatalf("many: %d entries, truncated %v", len(l.Entries), l.Truncated)
	}
	if !slices.IsSortedFunc(l.Entries, func(a, b protocol.FSEntry) int { return cmpEntries(a, b) }) {
		t.Fatal("truncated list not sorted")
	}
}

func TestFSMkdirRenameDelete(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "logs/a.log", "a")
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpMkdir, Path: "dados"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(fe.app, "dados")); err != nil || !fi.IsDir() {
		t.Fatalf("mkdir: %v", err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Fatalf("dir mode %v", fi.Mode().Perm())
	}
	if !fe.gaveToBot(t, "dados") {
		t.Fatal("new dir not given to the bot through its handle")
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpMkdir, Path: "dados"}); err == nil {
		t.Fatal("mkdir over existing accepted")
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRename, Path: "logs/a.log", NewPath: "dados/b.log"}); err != nil {
		t.Fatal(err)
	}
	if got := rdFile(t, fe.app, "dados/b.log"); got != "a" {
		t.Fatalf("renamed %q", got)
	}
	fe.write(t, "index2.js", "x")
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpRename, Path: "index2.js", NewPath: "index.js"}); err == nil {
		t.Fatal("rename over an existing file accepted")
	}
	if rdFile(t, fe.app, "index.js") != "v1" {
		t.Fatal("rename overwrote index.js")
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpDelete, Path: "dados"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(fe.app, "dados")); !os.IsNotExist(err) {
		t.Fatalf("dir not deleted: %v", err)
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpDelete, Path: "dados"}); err == nil {
		t.Fatal("delete of a missing path accepted")
	}
	if _, err := os.Stat(fe.app); err != nil {
		t.Fatal("app dir gone")
	}
}

func TestFilePutAtomic(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "data.db", "old contents")
	srv, conns, tuns := tunnelPanel(t)
	startTunnelClient(t, srv.URL, func(c *Client) { c.ServeFiles(fe.d) })
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// put sends data as chunks and, when end is set, the end marker; the agent's close is
	// the result.
	put := func(id, path string, data []byte, end bool, abort string) error {
		c := openKind(t, pc, tuns, id, protocol.TunnelFilePut, protocol.FileArgs{Path: path})
		res := make(chan error, 1)
		go func() { _, err := io.Copy(io.Discard, tunnel.NewReader(ctx, c)); res <- err }()
		cw := tunnel.NewChunkWriter(tunnel.NewWriter(ctx, c))
		cw.Write(data)
		if end {
			cw.Close()
		}
		if abort != "" {
			tunnel.CloseErr(c, abort)
		}
		return <-res
	}

	// Replacing a file: the old contents stay whole until the new ones are complete.
	payload := bytes.Repeat([]byte("novo-banco-"), 50000)
	if err := put("1", "data.db", payload[:200000], false, "o envio foi interrompido"); err == nil {
		t.Fatal("aborted put succeeded")
	}
	waitNoLeftovers(t, fe.app)
	if got := rdFile(t, fe.app, "data.db"); got != "old contents" {
		t.Fatalf("aborted put changed the file: %d bytes", len(got))
	}
	if err := put("2", "data.db", payload, true, ""); err != nil {
		t.Fatalf("put: %v", err)
	}
	if got := rdFile(t, fe.app, "data.db"); got != string(payload) {
		t.Fatalf("put wrote %d bytes", len(got))
	}
	if !fe.gaveToBot(t, "data.db") {
		t.Fatal("uploaded file not given to the bot through its handle")
	}
	if l := leftovers(t, fe.app); l != nil {
		t.Fatalf("temp files left: %v", l)
	}

	// A new file in a subdir; a missing dir, a dir as target and an escape are refused.
	fe.write(t, "cfg/.keep", "")
	if err := put("3", "cfg/config.yml", []byte("a: 1\n"), true, ""); err != nil {
		t.Fatal(err)
	}
	if rdFile(t, fe.app, "cfg/config.yml") != "a: 1\n" {
		t.Fatal("new file not written")
	}
	for i, p := range []string{"nada/x.txt", "cfg", "../x.txt"} {
		if err := put(fmt.Sprint(10+i), p, []byte("x"), true, ""); err == nil {
			t.Errorf("put %q accepted", p)
		}
	}

	// Over the limit: refused and nothing left behind.
	fe.d.maxFilePut = 1000
	err := put("20", "big.bin", make([]byte, 1001), true, "")
	if err == nil || !strings.Contains(err.Error(), "limite") {
		t.Fatalf("over limit: %v", err)
	}
	waitNoLeftovers(t, fe.app)
	if _, err := os.Stat(filepath.Join(fe.app, "big.bin")); !os.IsNotExist(err) {
		t.Fatal("oversized file written")
	}

	// file-get: the size, then exactly those bytes; a dir is refused.
	get := openKind(t, pc, tuns, "30", protocol.TunnelFileGet, protocol.FileArgs{Path: "data.db"})
	got, err := io.ReadAll(tunnel.NewReader(ctx, get))
	if err != nil || len(got) < 8 {
		t.Fatalf("file-get: %d bytes, %v", len(got), err)
	}
	if n := binary.BigEndian.Uint64(got[:8]); n != uint64(len(payload)) || !bytes.Equal(got[8:], payload) {
		t.Fatalf("file-get: size %d, %d bytes", n, len(got)-8)
	}
	get = openKind(t, pc, tuns, "31", protocol.TunnelFileGet, protocol.FileArgs{Path: "cfg"})
	if _, err := io.ReadAll(tunnel.NewReader(ctx, get)); err == nil {
		t.Fatal("file-get of a dir succeeded")
	}

	// bot.fs goes through the same client.
	r := call(t, pc, "40", protocol.TypeFS, protocol.FSReq{BotID: tid, Op: protocol.FSOpList, Path: "cfg"})
	var l protocol.FSListResp
	if r.Error != "" || json.Unmarshal(r.Payload, &l) != nil || len(l.Entries) != 2 {
		t.Fatalf("bot.fs list: %+v", r)
	}
	r = call(t, pc, "41", protocol.TypeFS, protocol.FSReq{BotID: tid, Op: protocol.FSOpRead, Path: "../x"})
	if r.Error == "" {
		t.Fatal("bot.fs escape accepted")
	}
}

func waitNoLeftovers(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for leftovers(t, dir) != nil {
		if time.Now().After(deadline) {
			t.Fatalf("temp files left: %v", leftovers(t, dir))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCleanFSPath(t *testing.T) {
	for in, want := range map[string]string{
		"": ".", ".": ".", "./": ".", "a": "a", "a/b": "a/b", "a//b/": "a/b", "./a/./b": "a/b", "dir with space/x y.txt": "dir with space/x y.txt",
	} {
		if got, err := cleanFSPath(in); err != nil || got != want {
			t.Errorf("cleanFSPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "../a", "a/../b", "/a", "a\x00b", strings.Repeat("a", 256), strings.Repeat("a/", 2100)} {
		if _, err := cleanFSPath(in); err == nil {
			t.Errorf("cleanFSPath(%q) accepted", in)
		}
	}
}

func TestFSOwnershipFailureLeavesNothing(t *testing.T) {
	fe := newFS(t)
	fe.write(t, "config.json", "old")
	fe.chownErr = errors.New("chown falhou")
	fi, _ := os.Stat(filepath.Join(fe.app, "config.json"))
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpWrite, Path: "config.json", Content: "new", ExpectMtime: fi.ModTime().UnixMilli()}); err == nil {
		t.Fatal("write succeeded without ownership")
	}
	if rdFile(t, fe.app, "config.json") != "old" || leftovers(t, fe.app) != nil {
		t.Fatalf("failed write left %q / %v", rdFile(t, fe.app, "config.json"), leftovers(t, fe.app))
	}
	if _, err := fe.fs(t, protocol.FSReq{Op: protocol.FSOpMkdir, Path: "dados"}); err == nil {
		t.Fatal("mkdir succeeded without ownership")
	}
	if _, err := os.Stat(filepath.Join(fe.app, "dados")); !os.IsNotExist(err) {
		t.Fatalf("failed mkdir left the dir: %v", err)
	}
	if err := fe.d.PutFile(context.Background(), tid, "novo.bin", strings.NewReader("x")); err == nil {
		t.Fatal("put succeeded without ownership")
	}
	if _, err := os.Stat(filepath.Join(fe.app, "novo.bin")); !os.IsNotExist(err) || leftovers(t, fe.app) != nil {
		t.Fatalf("failed put left files: %v %v", err, leftovers(t, fe.app))
	}
}

// An agent killed mid-write leaves its temp file in the bot's dir; the next start removes the
// ones older than an hour (a write in flight keeps its fresh one), never through a link.
func TestSweepFileTemps(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	now := time.Now()
	old := now.Add(-2 * time.Hour)
	files := map[string]time.Time{
		".lh-tmp-0011223344556677":        old,
		"src/.lh-tmp-8899aabbccddeeff":    old,
		"src/.lh-tmp-fresh000000000000":   now.Add(-10 * time.Minute),
		"src/notes.lh-tmp-000000000000":   old,
		"src/.lh-tmp-dir/keep-inside.txt": old,
	}
	for p, mt := range files {
		full := filepath.Join(app, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(full, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "fora")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	outTemp := filepath.Join(outside, ".lh-tmp-0000000000000000")
	os.WriteFile(outTemp, []byte("x"), 0o600)
	os.Chtimes(outTemp, old, old)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(app, "link")); err != nil {
			t.Fatal(err)
		}
	}
	e.d.SweepFileTemps(now)
	for p, want := range map[string]bool{
		".lh-tmp-0011223344556677":        false,
		"src/.lh-tmp-8899aabbccddeeff":    false,
		"src/.lh-tmp-fresh000000000000":   true,
		"src/notes.lh-tmp-000000000000":   true,
		"src/.lh-tmp-dir/keep-inside.txt": true,
	} {
		_, err := os.Stat(filepath.Join(app, filepath.FromSlash(p)))
		if (err == nil) != want {
			t.Fatalf("%s: exists=%v, want %v", p, err == nil, want)
		}
	}
	if _, err := os.Stat(outTemp); err != nil {
		t.Fatalf("temp file outside app/ removed: %v", err)
	}
}
