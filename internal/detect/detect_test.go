package detect

import (
	"archive/zip"
	"bytes"
	"errors"
	"reflect"
	"testing"

	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

func mkListing(t *testing.T, files map[string]string) *zipx.Listing {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := zipx.Inspect(bytes.NewReader(buf.Bytes()), int64(buf.Len()), zipx.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestDetectNodeStartScript(t *testing.T) {
	l := mkListing(t, map[string]string{
		"package.json": `{"scripts":{"start":"node src/bot.js"}}`,
		"src/bot.js":   "x",
	})
	r, err := Detect(l)
	if err != nil {
		t.Fatal(err)
	}
	if r.Language != protocol.LangNode || r.Entry != "src/bot.js" || r.SuggestedMemoryMB != 128 {
		t.Fatalf("got %+v", r)
	}
}

func TestDetectNodeMainFallback(t *testing.T) {
	l := mkListing(t, map[string]string{"package.json": `{"main":"app.js"}`, "app.js": "x"})
	r, _ := Detect(l)
	if r.Entry != "app.js" {
		t.Fatalf("got %+v", r)
	}
	l = mkListing(t, map[string]string{"package.json": `{}`, "index.js": "x"})
	r, _ = Detect(l)
	if r.Entry != "index.js" {
		t.Fatalf("got %+v", r)
	}
}

func TestDetectNodeHeavy(t *testing.T) {
	l := mkListing(t, map[string]string{
		"package.json": `{"dependencies":{"discord.js":"^14","@discordjs/voice":"^0.17","canvas":"^2"}}`,
		"index.js":     "x",
	})
	r, _ := Detect(l)
	want := []string{"@discordjs/voice", "canvas"}
	if !reflect.DeepEqual(r.HeavyDeps, want) || r.SuggestedMemoryMB != 256 {
		t.Fatalf("got %+v", r)
	}
}

func TestDetectPython(t *testing.T) {
	l := mkListing(t, map[string]string{
		"requirements.txt": "# c\n-r other.txt\n\ndiscord.py>=2.3\nPillow==10.0\n",
		"bot.py":           "x",
	})
	r, _ := Detect(l)
	if r.Language != protocol.LangPython || r.Entry != "bot.py" || !reflect.DeepEqual(r.HeavyDeps, []string{"pillow"}) || r.SuggestedMemoryMB != 256 {
		t.Fatalf("got %+v", r)
	}
}

func TestDetectPyproject(t *testing.T) {
	l := mkListing(t, map[string]string{"pyproject.toml": "[project]", "main.py": "x"})
	r, err := Detect(l)
	if err != nil || r.Language != protocol.LangPython || r.Entry != "main.py" {
		t.Fatalf("got %+v %v", r, err)
	}
}

func TestDetectAmbiguous(t *testing.T) {
	l := mkListing(t, map[string]string{"package.json": `{}`, "requirements.txt": "x"})
	r, err := Detect(l)
	if err != nil || !r.Ambiguous || r.Language != "" {
		t.Fatalf("got %+v %v", r, err)
	}
}

func TestDetectNoProject(t *testing.T) {
	l := mkListing(t, map[string]string{"README.md": "x"})
	if _, err := Detect(l); !errors.Is(err, ErrNoProject) {
		t.Fatalf("got %v", err)
	}
}

func TestDetectMissingEntryWarns(t *testing.T) {
	l := mkListing(t, map[string]string{"package.json": `{}`})
	r, _ := Detect(l)
	if r.Entry != "" || len(r.Warnings) != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestDetectInvalidPackageJSON(t *testing.T) {
	l := mkListing(t, map[string]string{"package.json": `{oops`, "index.js": "x"})
	r, _ := Detect(l)
	if r.Language != protocol.LangNode || r.Entry != "index.js" || len(r.Warnings) != 1 {
		t.Fatalf("got %+v", r)
	}
}

// utf16 encodes s as UTF-16 with a byte-order mark, like PowerShell's "pip freeze > requirements.txt".
func utf16Text(s string, bigEndian bool) string {
	var b []byte
	put := func(u uint16) {
		if bigEndian {
			b = append(b, byte(u>>8), byte(u))
		} else {
			b = append(b, byte(u), byte(u>>8))
		}
	}
	put(0xFEFF)
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			put(uint16(0xD800 + (r >> 10)))
			put(uint16(0xDC00 + (r & 0x3FF)))
			continue
		}
		put(uint16(r))
	}
	return string(b)
}

func TestDetectPackageJSONWithBOM(t *testing.T) {
	l := mkListing(t, map[string]string{
		"package.json": "\xef\xbb\xbf" + `{"main":"src/bot.js","dependencies":{"sharp":"^0.33"}}`,
		"src/bot.js":   "x",
	})
	r, err := Detect(l)
	if err != nil {
		t.Fatal(err)
	}
	if r.Entry != "src/bot.js" || !reflect.DeepEqual(r.HeavyDeps, []string{"sharp"}) || len(r.Warnings) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestDetectUTF16Requirements(t *testing.T) {
	for _, be := range []bool{false, true} {
		l := mkListing(t, map[string]string{
			"requirements.txt": utf16Text("discord.py==2.3.2\r\nPyNaCl==1.5.0\r\nnumpy==1.26\r\n", be),
			"main.py":          "x",
		})
		r, err := Detect(l)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r.HeavyDeps, []string{"numpy", "pynacl"}) || r.SuggestedMemoryMB != 256 {
			t.Fatalf("big-endian=%v: %+v", be, r)
		}
	}
}

func TestDetectUTF16PackageJSON(t *testing.T) {
	l := mkListing(t, map[string]string{
		"package.json": utf16Text(`{"main":"index.js","dependencies":{"canvas":"^2"}}`, false),
		"index.js":     "x",
	})
	r, err := Detect(l)
	if err != nil || r.Entry != "index.js" || !reflect.DeepEqual(r.HeavyDeps, []string{"canvas"}) {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestPythonNamesPEP503(t *testing.T) {
	got := pythonNames("\ufeffYT_DLP>=2024\nPillow\nwave.link\nPy-NaCl\nnumpy__x\n")
	want := []string{"yt-dlp", "pillow", "wave-link", "py-nacl", "numpy-x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	l := mkListing(t, map[string]string{"requirements.txt": "yt_dlp\nPyNaCl\n", "bot.py": "x"})
	if r, _ := Detect(l); !reflect.DeepEqual(r.HeavyDeps, []string{"pynacl", "yt-dlp"}) {
		t.Fatalf("%+v", r)
	}
}
