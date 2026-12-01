// Package ui serves the ikemen-host web UI (the embedded files of package web) on the local
// address the API runs on. It only serves the static files with safe headers; the session
// cookie, Host, Origin and X-Ikemen-Host checks belong to the API's handler, which wraps this one
// (spec §2.4.6).
package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/web"
)

// ContentSecurityPolicy is sent with every file: only this origin's own scripts, styles and
// images, no plugins, no <base> tricks, forms only to this origin and no framing.
const ContentSecurityPolicy = "default-src 'self'; base-uri 'none'; object-src 'none'; form-action 'self'; frame-ancestors 'none'"

// contentTypes are the only file types served; any other file is a 404.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".svg":  "image/svg+xml",
	".json": "application/json",
	".png":  "image/png",
	".ico":  "image/x-icon",
}

type file struct {
	data  []byte
	ctype string
	etag  string
}

type handler struct{ files map[string]file }

// Handler serves the embedded UI: "/" is index.html, other paths name files of package web.
// Only GET and HEAD are allowed. Every response carries the security headers of §2.4.6.
func Handler() http.Handler {
	h, err := newHandler(web.FS)
	if err != nil {
		// The files are built into the program; failing to read them is a build defect.
		panic("ui: " + err.Error())
	}
	return h
}

func newHandler(fsys fs.FS) (*handler, error) {
	h := &handler{files: map[string]file{}}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ct, ok := contentTypes[path.Ext(p)]
		if !ok {
			return nil // Go sources and anything else are never served
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		h.files[p] = file{data: b, ctype: ct, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
		return nil
	})
	return h, err
}

// SetSecurityHeaders sets the headers every UI and API response carries (§2.4.6).
func SetSecurityHeaders(hdr http.Header) {
	hdr.Set("Content-Security-Policy", ContentSecurityPolicy)
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Cross-Origin-Opener-Policy", "same-origin")
	hdr.Set("Cross-Origin-Resource-Policy", "same-origin")
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	SetSecurityHeaders(w.Header())
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	f, ok := h.files[name]
	if !ok || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.ctype)
	// no-cache: the browser revalidates (ETag), so a new program version is picked up at once.
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", f.etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.data))
}

// Files lists the served file names (for tests and the API's route table).
func Files() []string {
	h := Handler().(*handler)
	out := make([]string, 0, len(h.files))
	for k := range h.files {
		out = append(out, k)
	}
	return out
}
