// Package ikemenmodules holds the fork's Nakama server modules (the .lua files of this folder),
// built into ikemen-host as the default modules of the servers it runs ("modules_source":
// "embedded"). Nakama itself never reads this file: it loads only the .lua files of its
// runtime path.
package ikemenmodules

import (
	"embed"
	"io/fs"
)

//go:embed *.lua
var files embed.FS

// FS is the set of server modules: every *.lua file of nakama/modules, at the top level.
var FS fs.FS = files
