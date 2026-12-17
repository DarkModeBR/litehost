// Package detect identifies the language, entry file and heavy native
// dependencies of an uploaded bot project.
package detect

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

var ErrNoProject = errors.New("Não encontrei package.json, requirements.txt nem pyproject.toml na raiz do zip.")

const maxManifest = 1 << 20

// Result is the outcome of Detect.
type Result struct {
	Language          protocol.Language // "" when Ambiguous
	Ambiguous         bool              // both Node and Python markers present
	Entry             string            // "" + warning when not found
	HeavyDeps         []string
	SuggestedMemoryMB int // 128, or 256 when len(HeavyDeps)>0
	Warnings          []string
}

var startRe = regexp.MustCompile(`^node\s+(\S+\.(c|m)?js)$`)

var heavyNode = map[string]bool{
	"@discordjs/voice": true, "@discordjs/opus": true, "canvas": true,
	"@napi-rs/canvas": true, "sharp": true, "discord-player": true,
	"ffmpeg-static": true, "prism-media": true,
}

var heavyPython = map[string]bool{
	"pynacl": true, "pillow": true, "yt-dlp": true, "wavelink": true, "numpy": true,
}

type pkgJSON struct {
	Main         string            `json:"main"`
	Scripts      map[string]string `json:"scripts"`
	Dependencies map[string]string `json:"dependencies"`
}

func parsePkg(b []byte) (pkgJSON, error) {
	var p pkgJSON
	err := json.Unmarshal(decodeText(b), &p)
	return p, err
}

// decodeText returns b as UTF-8 without a byte-order mark. Windows tools write a UTF-8 BOM
// (Notepad) or UTF-16 with a BOM (PowerShell's "pip freeze > requirements.txt") (M15).
func decodeText(b []byte) []byte {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		be := b[0] == 0xFE
		b = b[2:]
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			if be {
				u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
			} else {
				u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
			}
		}
		return []byte(string(utf16.Decode(u)))
	}
	return b
}

var pep503Re = regexp.MustCompile(`[-_.]+`)

// normalizePyName applies PEP 503 name normalisation (lowercase, runs of -_. become -).
func normalizePyName(n string) string { return pep503Re.ReplaceAllString(strings.ToLower(n), "-") }

// Detect inspects the listing and reports what kind of project it holds.
func Detect(l *zipx.Listing) (Result, error) {
	hasNode := l.Has("package.json")
	hasPy := l.Has("requirements.txt") || l.Has("pyproject.toml")
	var r Result
	switch {
	case !hasNode && !hasPy:
		return r, ErrNoProject
	case hasNode && hasPy:
		r.Ambiguous = true
		r.SuggestedMemoryMB = 128
		r.Warnings = append(r.Warnings, "O zip tem arquivos de Node.js e de Python; escolha a linguagem manualmente.")
		return r, nil
	case hasNode:
		r.Language = protocol.LangNode
		raw, err := l.ReadFile("package.json", maxManifest)
		var pkg pkgJSON
		if err == nil {
			pkg, err = parsePkg(raw)
		}
		if err != nil {
			r.Warnings = append(r.Warnings, "Não consegui ler o package.json (JSON inválido ou grande demais).")
			raw = nil
		}
		r.Entry = NodeEntry(raw, l)
		if r.Entry == "" {
			r.Warnings = append(r.Warnings, "Não encontrei o arquivo principal do bot; informe-o manualmente.")
		}
		set := map[string]bool{}
		for name := range pkg.Dependencies {
			if heavyNode[name] {
				set[name] = true
			}
		}
		r.HeavyDeps = sortedKeys(set)
	default:
		r.Language = protocol.LangPython
		r.Entry = PythonEntry(l)
		if r.Entry == "" {
			r.Warnings = append(r.Warnings, "Não encontrei o arquivo principal do bot (main.py, bot.py ou app.py); informe-o manualmente.")
		}
		set := map[string]bool{}
		if l.Has("requirements.txt") {
			if b, err := l.ReadFile("requirements.txt", maxManifest); err == nil {
				for _, n := range pythonNames(string(decodeText(b))) {
					if heavyPython[n] {
						set[n] = true
					}
				}
			} else {
				r.Warnings = append(r.Warnings, "Não consegui ler o requirements.txt.")
			}
		}
		r.HeavyDeps = sortedKeys(set)
	}
	r.SuggestedMemoryMB = 128
	if len(r.HeavyDeps) > 0 {
		r.SuggestedMemoryMB = 256
	}
	return r, nil
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func pythonNames(s string) []string {
	var out []string
	s = strings.TrimPrefix(s, "\ufeff")
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
			continue
		}
		if i := strings.IndexAny(line, "[<>=~!; \t"); i >= 0 {
			line = line[:i]
		}
		if line != "" {
			out = append(out, normalizePyName(line))
		}
	}
	return out
}

func cleanRel(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = path.Clean(p)
	return strings.TrimPrefix(p, "./")
}

// NodeEntry picks the entry file: scripts.start "node X", then main, then index.js.
func NodeEntry(pkgJSONBytes []byte, l *zipx.Listing) string {
	if p, err := parsePkg(pkgJSONBytes); err == nil {
		if m := startRe.FindStringSubmatch(strings.TrimSpace(p.Scripts["start"])); m != nil {
			if f := cleanRel(m[1]); l.Has(f) {
				return f
			}
		}
		if p.Main != "" {
			if f := cleanRel(p.Main); l.Has(f) {
				return f
			}
		}
	}
	if l.Has("index.js") {
		return "index.js"
	}
	return ""
}

// PythonEntry picks main.py, bot.py or app.py (in that order).
func PythonEntry(l *zipx.Listing) string {
	for _, f := range []string{"main.py", "bot.py", "app.py"} {
		if l.Has(f) {
			return f
		}
	}
	return ""
}
