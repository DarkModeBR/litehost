package api_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// fsAgent is a fake agent with a flat in-memory file tree for bot.fs, file-get and file-put.
type fsAgent struct {
	f     *fixture
	token string

	mu       sync.Mutex
	files    map[string]string // path → content
	mtimes   map[string]int64
	reqs     []protocol.FSReq
	puts     []protocol.TunnelOpenReq
	received chan int64 // bytes of the current file-put received so far
	putFail  string     // when set, file-put fails with this reason after reading the data
}

func (f *fixture) fsAgent() *fsAgent {
	f.t.Helper()
	fa := &fsAgent{f: f, token: f.token, files: map[string]string{}, mtimes: map[string]int64{}, received: make(chan int64, 1024)}
	f.agentWith(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Bots: []protocol.BotState{}}, fa.handle)
	return fa
}

func (fa *fsAgent) set(path, content string, mtime int64) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	fa.files[path] = content
	fa.mtimes[path] = mtime
}

func (fa *fsAgent) get(path string) (string, bool) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	c, ok := fa.files[path]
	return c, ok
}

func (fa *fsAgent) handle(env protocol.Envelope) (any, error) {
	switch env.Type {
	case protocol.TypeFS:
		var req protocol.FSReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		fa.mu.Lock()
		defer fa.mu.Unlock()
		fa.reqs = append(fa.reqs, req)
		switch req.Op {
		case protocol.FSOpList:
			var out protocol.FSListResp
			for p, c := range fa.files {
				out.Entries = append(out.Entries, protocol.FSEntry{Name: p, Size: int64(len(c)), Mtime: fa.mtimes[p]})
			}
			return out, nil
		case protocol.FSOpRead:
			c, ok := fa.files[req.Path]
			if !ok {
				return nil, errors.New("Arquivo ou pasta não encontrado.")
			}
			return protocol.FSReadResp{Content: c, Mtime: fa.mtimes[req.Path], Size: int64(len(c))}, nil
		case protocol.FSOpWrite:
			if fa.mtimes[req.Path] != req.ExpectMtime {
				return nil, errors.New(protocol.FSConflict)
			}
			fa.files[req.Path] = req.Content
			fa.mtimes[req.Path] = req.ExpectMtime + 1000
			return protocol.FSWriteResp{Mtime: fa.mtimes[req.Path]}, nil
		case protocol.FSOpDelete:
			if req.Path == "." {
				return nil, errors.New("A pasta principal do bot não pode ser alterada.")
			}
		}
		return struct{}{}, nil
	case protocol.TypeTunnelOpen:
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		go fa.serve(req)
	}
	return struct{}{}, nil
}

func (fa *fsAgent) serve(req protocol.TunnelOpenReq) {
	c, _, err := hubtest.DialTunnel(fa.f.srv.URL, req.TunnelID, fa.token)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var args protocol.FileArgs
	_ = json.Unmarshal(req.Args, &args)
	switch req.Kind {
	case protocol.TunnelFileGet:
		content, ok := fa.get(args.Path)
		if !ok {
			_ = tunnel.CloseErr(c, "Arquivo ou pasta não encontrado.")
			return
		}
		var hdr [8]byte
		binary.BigEndian.PutUint64(hdr[:], uint64(len(content)))
		w := tunnel.NewWriter(ctx, c)
		w.Write(hdr[:])
		w.Write([]byte(content))
		_ = tunnel.CloseOK(c)
	case protocol.TunnelFilePut:
		fa.mu.Lock()
		fa.puts = append(fa.puts, req)
		fail := fa.putFail
		fa.mu.Unlock()
		r := tunnel.NewChunkReader(tunnel.NewReader(ctx, c))
		var buf bytes.Buffer
		chunk := make([]byte, 32<<10)
		for {
			n, err := r.Read(chunk)
			buf.Write(chunk[:n])
			if n > 0 {
				fa.received <- int64(buf.Len())
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return // the panel aborted: nothing is stored
			}
		}
		if fail != "" {
			_ = tunnel.CloseErr(c, fail)
			return
		}
		fa.set(args.Path, buf.String(), 1)
		_ = tunnel.CloseOK(c)
	}
}

func (fa *fsAgent) count() int {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	return len(fa.reqs)
}

func (fa *fsAgent) lastReq() protocol.FSReq {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.reqs) == 0 {
		return protocol.FSReq{}
	}
	return fa.reqs[len(fa.reqs)-1]
}

func TestFilesRequireSession(t *testing.T) {
	f := setup(t, 0)
	f.addBot("bot00001", f.node.ID)
	q := "?path=" + url.QueryEscape("config.json")
	for _, rt := range []struct{ method, path string }{
		{"GET", "/api/bots/bot00001/files" + q},
		{"GET", "/api/bots/bot00001/files/content" + q},
		{"PUT", "/api/bots/bot00001/files/content"},
		{"POST", "/api/bots/bot00001/files/mkdir"},
		{"POST", "/api/bots/bot00001/files/rename"},
		{"DELETE", "/api/bots/bot00001/files" + q},
		{"GET", "/api/bots/bot00001/files/download" + q},
		{"POST", "/api/bots/bot00001/files/upload?path="},
	} {
		if r := f.doJSON(rt.method, rt.path, map[string]string{"path": "x"}); r.code != http.StatusUnauthorized {
			t.Errorf("%s %s without session: %d %s", rt.method, rt.path, r.code, r.body)
		}
	}
	// A state change from another origin is refused even with a session.
	f.login()
	req, _ := http.NewRequest("POST", f.srv.URL+"/api/bots/bot00001/files/mkdir", strings.NewReader(`{"path":"x"}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin mkdir: %d", res.StatusCode)
	}
}

func TestFilesContentRoundTrip(t *testing.T) {
	f := setup(t, 0)
	f.login()
	f.addBot("bot00001", f.node.ID)

	// Offline machine: a clear error, no stuck request.
	if r := f.do("GET", "/api/bots/bot00001/files?path=", nil, nil); r.code != http.StatusServiceUnavailable {
		t.Fatalf("offline list: %d %s", r.code, r.body)
	}
	fa := f.fsAgent()
	fa.set("config.json", `{"prefix":"!"}`, 5000)

	r := f.do("GET", "/api/bots/bot00001/files?path="+url.QueryEscape("sub dir/a"), nil, nil)
	if r.code != 200 {
		t.Fatalf("list: %d %s", r.code, r.body)
	}
	var list struct {
		Path      string             `json:"path"`
		Entries   []protocol.FSEntry `json:"entries"`
		Truncated bool               `json:"truncated"`
	}
	r.json(t, &list)
	if len(list.Entries) != 1 || list.Entries[0].Name != "config.json" || list.Path != "sub dir/a" {
		t.Fatalf("list body: %s", r.body)
	}
	if q := fa.lastReq(); q.Op != protocol.FSOpList || q.Path != "sub dir/a" || q.BotID != "bot00001" {
		t.Fatalf("list req: %+v", q)
	}

	r = f.do("GET", "/api/bots/bot00001/files/content?path=config.json", nil, nil)
	var file protocol.FSReadResp
	if r.code != 200 {
		t.Fatalf("read: %d %s", r.code, r.body)
	}
	r.json(t, &file)
	if file.Content != `{"prefix":"!"}` || file.Mtime != 5000 {
		t.Fatalf("read body: %s", r.body)
	}

	newContent := "{\n  \"prefix\": \"?\",\n  \"html\": \"<b>&</b>\"\n}\n"
	r = f.doJSON("PUT", "/api/bots/bot00001/files/content", map[string]any{"path": "config.json", "content": newContent, "expectMtime": file.Mtime})
	if r.code != 200 {
		t.Fatalf("write: %d %s", r.code, r.body)
	}
	var wr protocol.FSWriteResp
	r.json(t, &wr)
	if got, _ := fa.get("config.json"); got != newContent || wr.Mtime != 6000 {
		t.Fatalf("written %q mtime %d", got, wr.Mtime)
	}
	// Saving again with the old mtime: the file changed since → 409 with the pt-BR message.
	r = f.doJSON("PUT", "/api/bots/bot00001/files/content", map[string]any{"path": "config.json", "content": "x", "expectMtime": file.Mtime})
	if r.code != http.StatusConflict || r.errMsg(t) != "O arquivo mudou desde que você abriu. Recarregue antes de salvar." {
		t.Fatalf("stale write: %d %s", r.code, r.body)
	}
	if got, _ := fa.get("config.json"); got != newContent {
		t.Fatal("stale write reached the file")
	}
	// Content over 1 MB never reaches the agent.
	n := fa.count()
	r = f.doJSON("PUT", "/api/bots/bot00001/files/content", map[string]any{"path": "big.txt", "content": strings.Repeat("a", protocol.MaxFSRead+1), "expectMtime": 0})
	if r.code != http.StatusRequestEntityTooLarge || fa.count() != n {
		t.Fatalf("big write: %d %s", r.code, r.body)
	}
	if r = f.doJSON("PUT", "/api/bots/bot00001/files/content", map[string]any{"path": "x"}); r.code != http.StatusBadRequest {
		t.Fatalf("write without content: %d %s", r.code, r.body)
	}

	// An agent error is the agent's pt-BR message.
	r = f.do("GET", "/api/bots/bot00001/files/content?path=nada.txt", nil, nil)
	if r.code != http.StatusBadRequest || r.errMsg(t) != "Arquivo ou pasta não encontrado." {
		t.Fatalf("missing read: %d %s", r.code, r.body)
	}

	if r = f.doJSON("POST", "/api/bots/bot00001/files/mkdir", map[string]string{"path": "dados"}); r.code != 200 {
		t.Fatalf("mkdir: %d %s", r.code, r.body)
	}
	if q := fa.lastReq(); q.Op != protocol.FSOpMkdir || q.Path != "dados" {
		t.Fatalf("mkdir req %+v", q)
	}
	if r = f.doJSON("POST", "/api/bots/bot00001/files/rename", map[string]string{"path": "a.txt", "newPath": "dados/b.txt"}); r.code != 200 {
		t.Fatalf("rename: %d %s", r.code, r.body)
	}
	if q := fa.lastReq(); q.Op != protocol.FSOpRename || q.Path != "a.txt" || q.NewPath != "dados/b.txt" {
		t.Fatalf("rename req %+v", q)
	}
	if r = f.do("DELETE", "/api/bots/bot00001/files?path=dados", nil, nil); r.code != 200 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if q := fa.lastReq(); q.Op != protocol.FSOpDelete || q.Path != "dados" {
		t.Fatalf("delete req %+v", q)
	}

	// Download: the bytes, a safe attachment name, no sniffing.
	fa.set("logs/saída \"1\".log", "linha 1\nlinha 2\n", 1)
	r = f.do("GET", "/api/bots/bot00001/files/download?path="+url.QueryEscape("logs/saída \"1\".log"), nil, nil)
	if r.code != 200 || string(r.body) != "linha 1\nlinha 2\n" {
		t.Fatalf("download: %d %q", r.code, r.body)
	}
	cd := r.hdr.Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "sa%C3%ADda") || strings.Contains(cd, "logs") {
		t.Fatalf("Content-Disposition %q", cd)
	}
	if r.hdr.Get("Content-Type") != "application/octet-stream" || r.hdr.Get("X-Content-Type-Options") != "nosniff" || r.hdr.Get("Content-Length") != "16" {
		t.Fatalf("download headers %v", r.hdr)
	}
	if csp := r.hdr.Get("Content-Security-Policy"); csp != "sandbox; default-src 'none'" {
		t.Fatalf("download CSP %q", csp)
	}
	r = f.do("GET", "/api/bots/bot00001/files/download?path=nada", nil, nil)
	if r.code != http.StatusBadRequest || r.errMsg(t) != "Arquivo ou pasta não encontrado." {
		t.Fatalf("missing download: %d %s", r.code, r.body)
	}

	// The probe checks a download would start, as JSON, without sending the file.
	r = f.do("GET", "/api/bots/bot00001/files/download?probe=1&path="+url.QueryEscape("logs/saída \"1\".log"), nil, nil)
	if r.code != 200 || strings.TrimSpace(string(r.body)) != "{}" || r.hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("probe: %d %q %v", r.code, r.body, r.hdr)
	}
	r = f.do("GET", "/api/bots/bot00001/files/download?probe=1&path=nada", nil, nil)
	if r.code != http.StatusBadRequest || r.errMsg(t) != "Arquivo ou pasta não encontrado." {
		t.Fatalf("missing probe: %d %s", r.code, r.body)
	}

	// Unknown bot; and while a move holds the bot every file op is refused.
	if r = f.do("GET", "/api/bots/zzzz9999/files?path=", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("unknown bot: %d", r.code)
	}
	unlock, ok := f.jobs().TryLock("bot00001", "move")
	if !ok {
		t.Fatal("lock")
	}
	n = fa.count()
	for _, rr := range []resp{
		f.do("GET", "/api/bots/bot00001/files?path=", nil, nil),
		f.do("GET", "/api/bots/bot00001/files/content?path=config.json", nil, nil),
		f.doJSON("PUT", "/api/bots/bot00001/files/content", map[string]any{"path": "config.json", "content": "x", "expectMtime": wr.Mtime}),
		f.doJSON("POST", "/api/bots/bot00001/files/mkdir", map[string]string{"path": "d"}),
		f.doJSON("POST", "/api/bots/bot00001/files/rename", map[string]string{"path": "a", "newPath": "b"}),
		f.do("DELETE", "/api/bots/bot00001/files?path=a", nil, nil),
		f.do("GET", "/api/bots/bot00001/files/download?path=config.json", nil, nil),
		f.uploadFile("bot00001", "", "a.txt", []byte("x")),
	} {
		if rr.code != http.StatusConflict || rr.errMsg(t) != "Já existe uma operação em andamento neste bot." {
			t.Errorf("during a move: %d %s", rr.code, rr.body)
		}
	}
	if fa.count() != n {
		t.Fatal("a file op reached the agent during a move")
	}
	unlock()
	// A daily backup does not block file ops.
	unlock, _ = f.jobs().TryLock("bot00001", "backup")
	if r = f.do("GET", "/api/bots/bot00001/files?path=", nil, nil); r.code != 200 {
		t.Fatalf("list during a backup: %d %s", r.code, r.body)
	}
	unlock()
}

func (f *fixture) uploadFile(botID, dir, name string, data []byte) resp {
	f.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	return f.do("POST", "/api/bots/"+botID+"/files/upload?path="+url.QueryEscape(dir), &buf, map[string]string{"Content-Type": mw.FormDataContentType()})
}

func TestFilesUploadStreams(t *testing.T) {
	f := setup(t, 1<<20)
	f.login()
	f.addBot("bot00001", f.node.ID)
	fa := f.fsAgent()

	// The body arrives in two halves; the agent must see the first half before the second is
	// sent, so nothing waits for (or buffers) the whole upload.
	data := bytes.Repeat([]byte("0123456789abcdef"), 40000) // 640 000 bytes
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		fw, _ := mw.CreateFormFile("file", "dados.db")
		fw.Write(data[:320000])
		deadline := time.After(5 * time.Second)
		for got := int64(0); got < 200000; {
			select {
			case got = <-fa.received:
			case <-deadline:
				pw.CloseWithError(errors.New("the agent saw nothing before the end of the upload"))
				return
			}
		}
		fw.Write(data[320000:])
		mw.Close()
		pw.Close()
	}()
	r := f.do("POST", "/api/bots/bot00001/files/upload?path="+url.QueryEscape("data"), pr, map[string]string{"Content-Type": mw.FormDataContentType()})
	if r.code != 200 {
		t.Fatalf("upload: %d %s", r.code, r.body)
	}
	if got, _ := fa.get("data/dados.db"); got != string(data) {
		t.Fatalf("agent stored %d bytes, want %d", len(got), len(data))
	}
	var out struct {
		Path string `json:"path"`
	}
	r.json(t, &out)
	if out.Path != "data/dados.db" {
		t.Fatalf("upload body %s", r.body)
	}
	fa.mu.Lock()
	if len(fa.puts) != 1 || fa.puts[0].BotID != "bot00001" || fa.puts[0].Kind != protocol.TunnelFilePut {
		t.Fatalf("puts %+v", fa.puts)
	}
	fa.mu.Unlock()

	// Root dir; the agent's failure reason comes back.
	for len(fa.received) > 0 {
		<-fa.received
	}
	fa.mu.Lock()
	fa.putFail = "Sem espaço em disco na máquina do bot."
	fa.mu.Unlock()
	r = f.uploadFile("bot00001", "", "a.txt", []byte("abc"))
	if r.code != http.StatusBadRequest || r.errMsg(t) != "Sem espaço em disco na máquina do bot." {
		t.Fatalf("agent failure: %d %s", r.code, r.body)
	}
	if _, ok := fa.get("a.txt"); ok {
		t.Fatal("failed put stored")
	}
	fa.mu.Lock()
	fa.putFail = ""
	fa.mu.Unlock()
	if r = f.uploadFile("bot00001", "", "a.txt", []byte("abc")); r.code != 200 {
		t.Fatalf("upload to root: %d %s", r.code, r.body)
	}
	if got, _ := fa.get("a.txt"); got != "abc" {
		t.Fatalf("root upload stored %q", got)
	}

	// Over the limit: 413 and the agent never stores it.
	for len(fa.received) > 0 {
		<-fa.received
	}
	r = f.uploadFile("bot00001", "", "grande.bin", make([]byte, 1<<20+1))
	if r.code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: %d %s", r.code, r.body)
	}
	if _, ok := fa.get("grande.bin"); ok {
		t.Fatal("oversized upload stored")
	}

	// Bad names and a missing file field.
	for _, name := range []string{"..", "."} {
		if r = f.uploadFile("bot00001", "", name, []byte("x")); r.code != http.StatusBadRequest {
			t.Errorf("name %q: %d %s", name, r.code, r.body)
		}
	}
	if r = f.do("POST", "/api/bots/bot00001/files/upload?path=", strings.NewReader("x"), map[string]string{"Content-Type": "text/plain"}); r.code != http.StatusBadRequest {
		t.Fatalf("not multipart: %d", r.code)
	}
}
