// Package webdist serves the embedded single-page app.
package webdist

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

const csp = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// Handler serves the embedded SPA. Unknown paths fall back to index.html. dev disables HSTS.
func Handler(dev bool) http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return newHandler(sub, dev)
}

func newHandler(fsys fs.FS, dev bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Método não permitido.", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		if !dev {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}

		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if strings.HasPrefix(name, "assets/") {
			f, err := fsys.Open(name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			f.Close()
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
			serveFile(w, r, fsys, name)
			return
		}
		if name != "" && name != "index.html" {
			if fi, err := fs.Stat(fsys, name); err == nil && fi.Mode().IsRegular() {
				h.Set("Cache-Control", "no-cache")
				serveFile(w, r, fsys, name)
				return
			}
		}
		h.Set("Cache-Control", "no-cache")
		if _, err := fs.Stat(fsys, "index.html"); err != nil {
			http.Error(w, "Interface web não incluída nesta build.", http.StatusServiceUnavailable)
			return
		}
		serveFile(w, r, fsys, "index.html")
	})
}

func serveFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string) {
	f, err := fsys.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	rs, ok := f.(interface {
		Read([]byte) (int, error)
		Seek(int64, int) (int64, error)
	})
	if err != nil || !ok {
		http.Error(w, "Erro interno.", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, name, fi.ModTime(), rs)
}
