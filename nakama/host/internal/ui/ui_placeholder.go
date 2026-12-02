// Package ui serves the embedded web UI of ikemen-host (spec §2, internal/ui and web/).
//
// This file is a placeholder so the program builds before the real UI lands: the UI task
// replaces the package (and deletes this file) at merge. The api package wraps Handler with
// the session, Host and Origin checks and the security headers.
package ui

import (
	"io"
	"net/http"
)

// Handler serves the UI's static files.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, placeholderPage)
	})
}

const placeholderPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>IKEMEN Server Host</title></head>
<body><h1>IKEMEN Server Host</h1>
<p>The web interface is not part of this build. Use the command line: <code>ikemen-host status</code>.</p>
</body></html>
`
