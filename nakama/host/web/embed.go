// Package web holds the ikemen-host web UI: plain HTML, CSS and JavaScript that the program
// serves on 127.0.0.1 (package ui). Nothing here is fetched from the internet: the page works
// offline, and every server-supplied string is written with textContent.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.css favicon.svg js/*.js
var files embed.FS

// FS is the UI's files: index.html, app.css, favicon.svg and js/*.js.
var FS fs.FS = files
