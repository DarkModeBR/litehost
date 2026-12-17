package uploads

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"litehost/internal/detect"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var nodeProject = map[string]string{
	"meu-bot/package.json": `{"main":"index.js"}`,
	"meu-bot/index.js":     "console.log(1)",
}

func TestSaveInspectsAndDetects(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	id, l, err := u.Save(bytes.NewReader(zipBytes(t, nodeProject)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("id %q", id)
	}
	if len(l.Files) != 2 || l.Root != "meu-bot" {
		t.Fatalf("listing %+v", l)
	}
	// The listing must stay readable after Save returns (detect reads package.json).
	res, err := detect.Detect(l)
	if err != nil || res.Entry != "index.js" {
		t.Fatalf("detect %+v %v", res, err)
	}
	p, l2, err := u.Open(id)
	if err != nil || len(l2.Files) != 2 {
		t.Fatalf("open %v %v", l2, err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v %v", fi.Mode(), err)
		}
	}
}

func TestSaveTooLarge(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	data := zipBytes(t, map[string]string{"package.json": strings.Repeat("x", 4096)})
	_, _, err := u.Save(bytes.NewReader(append(data, make([]byte, 2048)...)), 1024)
	var ie *InputError
	if !errors.As(err, &ie) || !ie.TooLarge {
		t.Fatalf("err %v", err)
	}
	if ie.Error() != "O zip passa de 1 KB." {
		t.Fatalf("msg %q", ie.Error())
	}
	if (&InputError{TooLarge: true, Msg: TooLargeMsg(100 << 20)}).Error() != "O zip passa de 100 MB." {
		t.Fatal(TooLargeMsg(100 << 20))
	}
	assertEmptyIncoming(t, u)
}

func TestSaveRejectsNonZip(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	_, _, err := u.Save(strings.NewReader("isto não é um zip"), 1<<20)
	var ie *InputError
	if !errors.As(err, &ie) || ie.TooLarge || ie.Error() != "O arquivo enviado não é um zip válido." {
		t.Fatalf("err %v", err)
	}
	_, _, err = u.Save(bytes.NewReader(zipBytes(t, map[string]string{"../evil.js": "x"})), 1<<20)
	if !errors.As(err, &ie) || !strings.HasPrefix(ie.Error(), "O zip contém um caminho inseguro") {
		t.Fatalf("err %v", err)
	}
	assertEmptyIncoming(t, u)
}

func assertEmptyIncoming(t *testing.T, u *Uploads) {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(u.Dir, "incoming"))
	if len(ents) != 0 {
		t.Fatalf("leftover files: %v", ents)
	}
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errors.New("conexão caiu") }

func TestSaveReadError(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	if _, _, err := u.Save(failReader{}, 1<<20); !errors.Is(err, ErrReceive) {
		t.Fatalf("err %v", err)
	}
	assertEmptyIncoming(t, u)
}

func TestOpenRejectsBadIDs(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	for _, id := range []string{"", "../../etc/passwd", "ABCDEF0123456789ABCDEF0123456789",
		"0123456789abcdef0123456789abcde", "0123456789abcdef0123456789abcdef"} {
		if _, _, err := u.Open(id); !errors.Is(err, ErrInvalidUpload) {
			t.Fatalf("%q: %v", id, err)
		}
	}
	if ErrInvalidUpload.Error() != "Upload inválido ou expirado." {
		t.Fatal(ErrInvalidUpload)
	}
}

func newUploads(t *testing.T) (*Uploads, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Uploads{Dir: filepath.Join(dir, "files"), Store: st}, st
}

func addBot(t *testing.T, st *store.Store, id string) {
	t.Helper()
	n, err := st.CreateNode("vps"+id, "hash"+id, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateBot(store.Bot{ID: id, Name: id, NodeID: n.ID, Language: protocol.LangNode, Entry: "index.js", MemoryMB: 128, Enabled: true}); err != nil {
		t.Fatal(err)
	}
}

func TestPromoteKeepsThreeVersions(t *testing.T) {
	u, st := newUploads(t)
	addBot(t, st, "abcd1234")
	id1, _, err := u.Save(bytes.NewReader(zipBytes(t, nodeProject)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := u.Promote(id1, "abcd1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.Open(id1); !errors.Is(err, ErrInvalidUpload) {
		t.Fatal("upload not consumed")
	}
	if !v1.Current || v1.FileCount != 2 || v1.Size == 0 || !ValidVersionID(v1.ID) {
		t.Fatalf("%+v", v1)
	}
	if want := filepath.Join(u.Dir, "bots", "abcd1234", v1.ID+".zip"); u.VersionPath("abcd1234", v1.ID) != want {
		t.Fatal(u.VersionPath("abcd1234", v1.ID))
	}
	if u.VersionPath("../x", v1.ID) != "" || u.VersionPath("abcd1234", "../../x") != "" {
		t.Fatal("VersionPath accepted a bad id")
	}
	ids := []string{v1.ID}
	for i := 0; i < 3; i++ {
		data := zipBytes(t, map[string]string{"main.py": strings.Repeat("x", i+1), "requirements.txt": ""})
		id, _, err := u.Save(bytes.NewReader(data), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		v, err := u.Promote(id, "abcd1234")
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(u.VersionPath("abcd1234", v.ID))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("version file: %v", err)
		}
		ids = append(ids, v.ID)
	}
	if _, err := os.Stat(u.VersionPath("abcd1234", ids[0])); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pruned zip kept on disk")
	}
	for _, id := range ids[1:] {
		if _, err := os.Stat(u.VersionPath("abcd1234", id)); err != nil {
			t.Fatalf("kept version missing: %v", err)
		}
	}
	if c, _ := st.CurrentVersion("abcd1234"); c.ID != ids[3] {
		t.Fatalf("current %+v", c)
	}
	if _, err := u.Promote(id1, "abcd1234"); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("promote twice: %v", err)
	}
	if _, err := u.Promote("zz", "abcd1234"); !errors.Is(err, ErrInvalidUpload) {
		t.Fatal(err)
	}
	id3, _, _ := u.Save(bytes.NewReader(zipBytes(t, nodeProject)), 1<<20)
	if _, err := u.Promote(id3, "../../x"); err == nil {
		t.Fatal("promote accepted bad bot id")
	}
	if err := u.RemoveBot("abcd1234"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(u.Dir, "bots", "abcd1234")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("bot dir kept")
	}
}

func TestLegacyZipMigratesToVersion(t *testing.T) {
	u, st := newUploads(t)
	addBot(t, st, "abcd1234")
	addBot(t, st, "efgh5678")
	data := zipBytes(t, nodeProject)
	if err := os.MkdirAll(filepath.Join(u.Dir, "bots"), 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(u.Dir, "bots", "abcd1234.zip")
	if err := os.WriteFile(legacy, data, 0o600); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(u.Dir, "bots", "zzzz9999.zip") // no such bot: untouched
	if err := os.WriteFile(orphan, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // idempotent
		if err := u.MigrateLegacy(); err != nil {
			t.Fatal(err)
		}
	}
	vs, _ := st.ListVersions("abcd1234")
	if len(vs) != 1 || !vs[0].Current || vs[0].FileCount != 2 || vs[0].Size != int64(len(data)) {
		t.Fatalf("%+v", vs)
	}
	got, err := os.ReadFile(u.VersionPath("abcd1234", vs[0].ID))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("moved zip: %v", err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy zip kept")
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("orphan touched")
	}
	if vs, _ := st.ListVersions("efgh5678"); len(vs) != 0 {
		t.Fatalf("%+v", vs)
	}
}

func TestCleanup(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	oldID, _, _ := u.Save(bytes.NewReader(zipBytes(t, nodeProject)), 1<<20)
	newID, _, _ := u.Save(bytes.NewReader(zipBytes(t, nodeProject)), 1<<20)
	oldPath, _, _ := u.Open(oldID)
	past := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(oldPath, past, past); err != nil {
		t.Fatal(err)
	}
	u.Cleanup(time.Hour, time.Now())
	if _, _, err := u.Open(oldID); !errors.Is(err, ErrInvalidUpload) {
		t.Fatal("old upload kept")
	}
	if _, _, err := u.Open(newID); err != nil {
		t.Fatal("new upload removed")
	}
	u.Discard(newID)
	if _, _, err := u.Open(newID); !errors.Is(err, ErrInvalidUpload) {
		t.Fatal("discard kept upload")
	}
}

func TestMigrateLegacyConvergesAfterInterruption(t *testing.T) {
	data := zipBytes(t, nodeProject)
	setup := func(t *testing.T) (*Uploads, *store.Store, string) {
		u, st := newUploads(t)
		addBot(t, st, "abcd1234")
		if err := os.MkdirAll(filepath.Join(u.Dir, "bots", "abcd1234"), 0o700); err != nil {
			t.Fatal(err)
		}
		legacy := filepath.Join(u.Dir, "bots", "abcd1234.zip")
		if err := os.WriteFile(legacy, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return u, st, legacy
	}
	check := func(t *testing.T, u *Uploads, st *store.Store, legacy string) {
		t.Helper()
		if err := u.MigrateLegacy(); err != nil {
			t.Fatal(err)
		}
		vs, _ := st.ListVersions("abcd1234")
		if len(vs) != 1 || !vs[0].Current {
			t.Fatalf("%+v", vs)
		}
		got, err := os.ReadFile(u.VersionPath("abcd1234", vs[0].ID))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("current zip not served intact: %v", err)
		}
		if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("legacy kept")
		}
		ents, _ := os.ReadDir(filepath.Join(u.Dir, "bots", "abcd1234"))
		if len(ents) != 1 {
			t.Fatalf("stray files: %v", ents)
		}
	}
	t.Run("partial copy left by a crash", func(t *testing.T) {
		u, st, legacy := setup(t)
		os.WriteFile(filepath.Join(u.Dir, "bots", "abcd1234", "mig-123.part"), data[:5], 0o600)
		check(t, u, st, legacy)
	})
	t.Run("version file without a row", func(t *testing.T) {
		u, st, legacy := setup(t)
		os.WriteFile(u.VersionPath("abcd1234", NewVersionID()), data, 0o600)
		check(t, u, st, legacy)
	})
	t.Run("truncated version file without a row", func(t *testing.T) {
		u, st, legacy := setup(t)
		os.WriteFile(u.VersionPath("abcd1234", NewVersionID()), data[:7], 0o600)
		check(t, u, st, legacy)
	})
	t.Run("row added but legacy not yet removed", func(t *testing.T) {
		u, st, legacy := setup(t)
		v := store.Version{ID: NewVersionID(), BotID: "abcd1234", CreatedAt: time.Now(), Size: int64(len(data)), FileCount: 2}
		os.WriteFile(u.VersionPath("abcd1234", v.ID), data, 0o600)
		if _, err := st.AddVersion(v); err != nil {
			t.Fatal(err)
		}
		check(t, u, st, legacy)
	})
	t.Run("row present but its file lost", func(t *testing.T) {
		u, st, legacy := setup(t)
		v := store.Version{ID: NewVersionID(), BotID: "abcd1234", CreatedAt: time.Now(), Size: int64(len(data)), FileCount: 2}
		if _, err := st.AddVersion(v); err != nil {
			t.Fatal(err)
		}
		check(t, u, st, legacy)
	})
}
