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

func TestPromoteReplacesAndConsumes(t *testing.T) {
	u := &Uploads{Dir: t.TempDir()}
	id1, _, err := u.Save(bytes.NewReader(zipBytes(t, nodeProject)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Promote(id1, "abcd1234"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.Open(id1); !errors.Is(err, ErrInvalidUpload) {
		t.Fatal("upload not consumed")
	}
	second := zipBytes(t, map[string]string{"requirements.txt": "", "main.py": ""})
	id2, _, err := u.Save(bytes.NewReader(second), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Promote(id2, "abcd1234"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(u.BotZip("abcd1234"))
	if err != nil || !bytes.Equal(got, second) {
		t.Fatalf("bot zip not replaced: %v", err)
	}
	if want := filepath.Join(u.Dir, "bots", "abcd1234.zip"); u.BotZip("abcd1234") != want {
		t.Fatal(u.BotZip("abcd1234"))
	}
	if u.BotZip("../x") != "" {
		t.Fatal("BotZip accepted a bad id")
	}
	if err := u.Promote(id2, "abcd1234"); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("promote twice: %v", err)
	}
	if err := u.Promote("zz", "abcd1234"); !errors.Is(err, ErrInvalidUpload) {
		t.Fatal(err)
	}
	id3, _, _ := u.Save(bytes.NewReader(second), 1<<20)
	if err := u.Promote(id3, "../../x"); err == nil {
		t.Fatal("promote accepted bad bot id")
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
