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
