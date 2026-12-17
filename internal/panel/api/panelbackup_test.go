package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"litehost/internal/panel/panelbackup"
	"litehost/internal/protocol"
)

func TestPanelBackupDownloadRequiresSession(t *testing.T) {
	f := setup(t, 0)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/panel-backup/download"},
		{"GET", "/api/panel-backup/download?probe=1"},
		{"GET", "/api/panel-backup"},
		{"POST", "/api/panel-backup"},
	} {
		r := f.do(c.method, c.path, nil, nil)
		if r.code != 401 || r.hdr.Get("Content-Type") != "application/json" || bytes.Contains(r.body, []byte("PK")) {
			t.Fatalf("%s %s without session: %d %q %v", c.method, c.path, r.code, r.body, r.hdr)
		}
	}

	f.login()
	r := f.do("GET", "/api/panel-backup/download?probe=1", nil, nil)
	if r.code != 200 || strings.TrimSpace(string(r.body)) != "{}" {
		t.Fatalf("probe: %d %s", r.code, r.body)
	}
	r = f.do("GET", "/api/panel-backup/download", nil, nil)
	want := fmt.Sprintf(`attachment; filename="litehost-painel-%s.zip"`, time.Now().Format("2006-01-02"))
	if r.code != 200 || r.hdr.Get("Content-Type") != "application/zip" || r.hdr.Get("Content-Disposition") != want ||
		r.hdr.Get("Cache-Control") != "no-store" || r.hdr.Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
		r.hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d %v", r.code, r.hdr)
	}
	zr, err := zip.NewReader(bytes.NewReader(r.body), int64(len(r.body)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, zf := range zr.File {
		names = append(names, zf.Name)
	}
	if j := strings.Join(names, ","); !strings.Contains(j, "manifest.json") || !strings.Contains(j, "panel.db") || !strings.Contains(j, "secret.key") {
		t.Fatalf("zip %s", j)
	}
}

func TestPanelBackupStatusAndStart(t *testing.T) {
	f := setup(t, 0)
	f.login()
	var st struct {
		Last    *map[string]any `json:"last"`
		LastOK  *map[string]any `json:"lastOk"`
		Running bool            `json:"running"`
	}
	r := f.do("GET", "/api/panel-backup", nil, nil)
	if r.code != 200 {
		t.Fatalf("status %d %s", r.code, r.body)
	}
	r.json(t, &st)
	if st.Last != nil || st.LastOK != nil || st.Running {
		t.Fatalf("empty status %s", r.body)
	}

	// No machine other than the panel's online: 503 with the reason, nothing recorded.
	r = f.do("POST", "/api/panel-backup", nil, nil)
	if r.code != 503 || r.errMsg(t) != panelbackup.ErrNoTarget.Error() {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	if _, err := f.st.GetSetting(panelbackup.SettingLast); err == nil {
		t.Fatal("a refused start was recorded")
	}

	// The status shows the machine's current name and whether it is online now.
	b, _ := json.Marshal(panelbackup.Status{At: 1765944000, NodeID: f.node.ID, NodeName: "nome antigo", Size: 1234})
	f.st.SetSetting(panelbackup.SettingLast, string(b))
	f.st.SetSetting(panelbackup.SettingLastOK, string(b))
	var view struct {
		Last struct {
			At        int64  `json:"at"`
			NodeID    string `json:"nodeId"`
			NodeName  string `json:"nodeName"`
			Size      int64  `json:"size"`
			Error     string `json:"error"`
			Available bool   `json:"available"`
		} `json:"last"`
	}
	r = f.do("GET", "/api/panel-backup", nil, nil)
	r.json(t, &view)
	if view.Last.NodeName != "vps1" || view.Last.Size != 1234 || view.Last.At != 1765944000 || view.Last.Available {
		t.Fatalf("view %s", r.body)
	}
	f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	r = f.do("GET", "/api/panel-backup", nil, nil)
	r.json(t, &view)
	if !view.Last.Available {
		t.Fatalf("view online %s", r.body)
	}
}

// A snapshot that fails after bytes were sent drops the connection: the browser sees a cut
// download, never a zip that looks whole.
func TestPanelBackupDownloadAbortsAfterFirstByte(t *testing.T) {
	f := setup(t, 0)
	f.login()
	noise := make([]byte, 64<<10)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetSetting("ruido", hex.EncodeToString(noise)); err != nil { // panel.db fills the zip's buffer
		t.Fatal(err)
	}
	dir := filepath.Dir(f.up.Dir)
	if err := os.Remove(filepath.Join(dir, "secret.key")); err != nil { // read after panel.db
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", f.srv.URL+"/api/panel-backup/download", nil)
	req.Header.Set("Origin", origin)
	for _, c := range f.client.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	body, err := io.ReadAll(res.Body)
	if err == nil {
		t.Fatalf("download ended cleanly after the snapshot failed (%d bytes)", len(body))
	}
	if len(body) == 0 {
		t.Fatal("nothing was sent before the failure")
	}
}

// While a panel backup runs, the download probe answers 409 at once (it would only wait).
func TestPanelBackupDownloadBusyWhileRunning(t *testing.T) {
	f := setup(t, 0)
	f.login()
	release, err := f.jobs().Heavy(context.Background(), "painel")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// The fixture's machine (not the panel's) is online, so "Fazer agora" starts and then
	// queues on the slot; its agent refuses the tunnel, so the backup ends fast once released.
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	a.Handle(func(env protocol.Envelope) (any, error) { return nil, errors.New("recusado no teste") })
	if r := f.do("POST", "/api/panel-backup", nil, nil); r.code != 202 {
		t.Fatalf("start %d %s", r.code, r.body)
	}
	for _, path := range []string{"/api/panel-backup/download?probe=1", "/api/panel-backup/download"} {
		r := f.do("GET", path, nil, nil)
		if r.code != 409 || r.errMsg(t) != panelbackup.ErrBusyDownload.Error() {
			t.Fatalf("%s: %d %s", path, r.code, r.body)
		}
	}
	release()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var st struct {
			Running bool `json:"running"`
		}
		f.do("GET", "/api/panel-backup", nil, nil).json(t, &st)
		if !st.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backup never ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r := f.do("GET", "/api/panel-backup/download?probe=1", nil, nil); r.code != 200 {
		t.Fatalf("probe after: %d %s", r.code, r.body)
	}
}
