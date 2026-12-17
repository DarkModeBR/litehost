package api_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"litehost/internal/panel/api"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

// promoteFiles stores a zip with the given files as bot id's newest version.
func (f *fixture) promoteFiles(id string, files map[string]string) (store.Version, []byte) {
	f.t.Helper()
	data := makeZip(f.t, files)
	up, _, err := f.up.Save(bytes.NewReader(data), 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	v, err := f.up.Promote(up, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return v, data
}

func TestRollbackRunsUpdateWithOldVersion(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	if err := f.st.SetEnv("abcd1234", map[string]string{"TOKEN": "x"}); err != nil {
		t.Fatal(err)
	}
	old, _ := f.promoteFiles("abcd1234", nodeZip)
	cur, _ := f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "// v2"})
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Caps: protocol.AgentCaps()})
	got := make(chan protocol.DeployReq, 1)
	a.Handle(func(env protocol.Envelope) (any, error) {
		if env.Type == protocol.TypeDeploy {
			var req protocol.DeployReq
			env.Decode(&req)
			got <- req
		}
		return struct{}{}, nil
	})
	f.login()
	if c, _ := f.st.CurrentVersion("abcd1234"); c.ID != cur.ID {
		t.Fatalf("current before: %+v", c)
	}
	r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/apply", map[string]any{"overwrite": []string{"data.db"}})
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	select {
	case req := <-got:
		if req.Mode != "update" || req.VersionID != old.ID || req.Spec.ID != "abcd1234" ||
			req.Env["TOKEN"] != "x" || len(req.Overwrite) != 1 || req.ReplaceAll {
			t.Fatalf("deploy %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent got no deploy")
	}
	if c, _ := f.st.CurrentVersion("abcd1234"); c.ID != old.ID {
		t.Fatalf("current after: %+v", c)
	}
	var list []struct {
		ID      string `json:"id"`
		Current bool   `json:"current"`
		Size    int64  `json:"size"`
	}
	f.do("GET", "/api/bots/abcd1234/versions", nil, nil).json(t, &list)
	if len(list) != 2 || list[0].ID != cur.ID || list[0].Current || list[1].ID != old.ID || !list[1].Current || list[1].Size == 0 {
		t.Fatalf("%+v", list)
	}
}

func TestRollbackAgentErrorKeepsCurrent(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	old, _ := f.promoteFiles("abcd1234", nodeZip)
	cur, _ := f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "// v2"})
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Caps: protocol.AgentCaps()})
	a.Handle(func(env protocol.Envelope) (any, error) { return nil, http.ErrAbortHandler })
	f.login()
	before, _ := f.st.GetBot("abcd1234")
	if r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/apply", map[string]any{}); r.code == 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if c, _ := f.st.CurrentVersion("abcd1234"); c.ID != cur.ID {
		t.Fatalf("current changed: %+v", c)
	}
	if b, _ := f.st.GetBot("abcd1234"); b.Status != before.Status {
		t.Fatalf("status %q", b.Status)
	}
}

func TestAgentDownloadServesRequestedVersion(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	old, oldData := f.promoteFiles("abcd1234", nodeZip)
	_, newData := f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "// v2"})
	get := func(q string) resp {
		return f.do("GET", "/api/agent/download/abcd1234"+q, nil, map[string]string{"Authorization": "Bearer " + f.token})
	}
	if r := get(""); r.code != 200 || !bytes.Equal(r.body, newData) {
		t.Fatalf("default: %d", r.code)
	}
	if r := get("?version=" + old.ID); r.code != 200 || !bytes.Equal(r.body, oldData) {
		t.Fatalf("old: %d", r.code)
	}
	if r := get("?version=0123456789abcdef"); r.code != http.StatusNotFound {
		t.Fatalf("unknown version: %d", r.code)
	}
	if r := get("?version=..%2fx"); r.code != http.StatusBadRequest {
		t.Fatalf("bad version: %d", r.code)
	}
	// A version of another bot is not served under this one.
	f.addBot("efgh5678", f.node.ID)
	other, _ := f.promoteFiles("efgh5678", nodeZip)
	if r := get("?version=" + other.ID); r.code != http.StatusNotFound {
		t.Fatalf("other bot's version: %d", r.code)
	}
}

func TestRollbackConflictsWithRunningJob(t *testing.T) {
	j := jobs.New()
	f := setupWith(t, 1<<20, func(c *api.Config) { c.Jobs = j })
	f.addBot("abcd1234", f.node.ID)
	old, _ := f.promoteFiles("abcd1234", nodeZip)
	f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "// v2"})
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Caps: protocol.AgentCaps()})
	okAgent(a)
	f.login()
	unlock, ok := j.TryLock("abcd1234", "backup")
	if !ok {
		t.Fatal("lock")
	}
	r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/apply", map[string]any{})
	if r.code != http.StatusConflict || r.errMsg(t) != "Já existe uma operação em andamento neste bot." {
		t.Fatalf("rollback: %d %s", r.code, r.body)
	}
	// The ordinary update deploy takes the same lock.
	up := f.uploadID(nodeZip)
	r = f.doJSON("POST", "/api/bots/abcd1234/update", map[string]any{"uploadId": up})
	if r.code != http.StatusConflict || r.errMsg(t) != "Já existe uma operação em andamento neste bot." {
		t.Fatalf("update: %d %s", r.code, r.body)
	}
	if _, _, err := f.up.Open(up); err != nil {
		t.Fatal("upload consumed by a refused update")
	}
	unlock()
	if r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/apply", map[string]any{}); r.code != 200 {
		t.Fatalf("after unlock: %d %s", r.code, r.body)
	}
	if j.Busy("abcd1234") {
		t.Fatal("lock leaked")
	}
}

func TestUpdateKeepsOnlyThreeVersions(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Caps: protocol.AgentCaps()})
	okAgent(a)
	f.login()
	for i := 0; i < 4; i++ {
		up := f.uploadID(map[string]string{"package.json": "{}", "index.js": string(rune('a' + i))})
		if r := f.doJSON("POST", "/api/bots/abcd1234/update", map[string]any{"uploadId": up}); r.code != 200 {
			t.Fatalf("%d %s", r.code, r.body)
		}
	}
	vs, _ := f.st.ListVersions("abcd1234")
	if len(vs) != 3 || !vs[0].Current {
		t.Fatalf("%+v", vs)
	}
}

func TestPreviewVersion(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	old, _ := f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "", "data.db": ""})
	f.promoteFiles("abcd1234", nodeZip)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Caps: protocol.AgentCaps()})
	got := make(chan protocol.PreviewUpdateReq, 1)
	a.Handle(func(env protocol.Envelope) (any, error) {
		var req protocol.PreviewUpdateReq
		env.Decode(&req)
		got <- req
		return protocol.PreviewUpdateResp{Conflicts: []string{"data.db"}, DataFiles: []string{"data.db"}}, nil
	})
	f.login()
	r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/preview", map[string]any{})
	var out struct {
		Conflicts     []string       `json:"conflicts"`
		ConflictCount int            `json:"conflictCount"`
		DataFileCount int            `json:"dataFileCount"`
		Detection     map[string]any `json:"detection"`
	}
	r.json(t, &out)
	if r.code != 200 || len(out.Conflicts) != 1 || out.DataFileCount != 1 || out.Detection["language"] != "node" {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if req := <-got; req.BotID != "abcd1234" || len(req.ZipFiles) != 3 || req.VersionID != old.ID {
		t.Fatalf("%+v", req)
	}
	if r := f.doJSON("POST", "/api/bots/abcd1234/versions/0123456789abcdef/preview", map[string]any{}); r.code != 404 {
		t.Fatalf("unknown: %d", r.code)
	}
}

func TestLegacyZipStillServedAfterInterruptedMigration(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	data := makeZip(t, nodeZip)
	bots := filepath.Join(f.up.Dir, "bots")
	if err := os.MkdirAll(filepath.Join(bots, "abcd1234"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bots, "abcd1234.zip"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	// A crash left a truncated copy behind without a row.
	if err := os.WriteFile(f.up.VersionPath("abcd1234", "0123456789abcdef"), data[:9], 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // the second run is a no-op
		if err := f.up.MigrateLegacy(); err != nil {
			t.Fatal(err)
		}
		r := f.do("GET", "/api/agent/download/abcd1234", nil, map[string]string{"Authorization": "Bearer " + f.token})
		if r.code != 200 || !bytes.Equal(r.body, data) {
			t.Fatalf("run %d: %d, %d bytes", i, r.code, len(r.body))
		}
	}
}

// After the panel is recovered from a panel backup the versions are listed but their zips are
// gone: the list says so, and preview and rollback answer 410 with a clear message.
func TestVersionWithoutZipIsUnavailable(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	old, _ := f.promoteFiles("abcd1234", nodeZip)
	cur, _ := f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "// v2"})
	if err := os.Remove(f.up.VersionPath("abcd1234", old.ID)); err != nil {
		t.Fatal(err)
	}
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Caps: protocol.AgentCaps()})
	calls := 0
	a.Handle(func(env protocol.Envelope) (any, error) { calls++; return struct{}{}, nil })
	f.login()

	var list []struct {
		ID        string `json:"id"`
		Available bool   `json:"available"`
	}
	r := f.do("GET", "/api/bots/abcd1234/versions", nil, nil)
	r.json(t, &list)
	avail := map[string]bool{}
	for _, v := range list {
		avail[v.ID] = v.Available
	}
	if r.code != 200 || len(list) != 2 || avail[old.ID] || !avail[cur.ID] {
		t.Fatalf("%d %s", r.code, r.body)
	}
	for _, op := range []string{"preview", "apply"} {
		r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/"+op, map[string]any{})
		if r.code != http.StatusGone || !strings.Contains(string(r.body), "não está disponível") {
			t.Fatalf("%s: %d %s", op, r.code, r.body)
		}
	}
	if calls != 0 {
		t.Fatalf("agent called %d times", calls)
	}
	if c, _ := f.st.CurrentVersion("abcd1234"); c.ID != cur.ID {
		t.Fatalf("current changed: %+v", c)
	}
}

// An agent from before v0.3 ignores the versionId of a deploy or preview and uses the current
// zip: a rollback or preview on its machine is refused, nothing is sent to it, and the chosen
// version does not become current.
func TestRollbackRefusedOnOldAgent(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	old, _ := f.promoteFiles("abcd1234", nodeZip)
	cur, _ := f.promoteFiles("abcd1234", map[string]string{"package.json": "{}", "index.js": "// v2"})
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, AgentVersion: "0.2.0"}) // no caps
	var calls atomic.Int32
	a.Handle(func(env protocol.Envelope) (any, error) { calls.Add(1); return struct{}{}, nil })
	f.login()
	before, _ := f.st.GetBot("abcd1234")
	for _, op := range []string{"preview", "apply"} {
		r := f.doJSON("POST", "/api/bots/abcd1234/versions/"+old.ID+"/"+op, map[string]any{})
		if r.code != http.StatusConflict || r.errMsg(t) != protocol.MsgOldAgent {
			t.Fatalf("%s: %d %s", op, r.code, r.body)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("agent called %d times", n)
	}
	if c, _ := f.st.CurrentVersion("abcd1234"); c.ID != cur.ID {
		t.Fatalf("current changed: %+v", c)
	}
	if b, _ := f.st.GetBot("abcd1234"); b.Status != before.Status {
		t.Fatalf("status %q", b.Status)
	}
}
