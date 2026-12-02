// Command ikemen-host runs online servers for an IKEMEN GO game (Nakama, PostgreSQL, Caddy and
// the UDP relay), publishes and follows the game's signed server list, and serves its setup
// wizard and dashboard as a local web page on 127.0.0.1. See nakama/hosting.md.
//
// Windows builds come in two copies of the same code: ikemen-host.exe (a console program, for
// the command line and double-clicking) and ikemen-host-bg.exe, built with -ldflags -H
// windowsgui, which has no console window; autostart and `run --background` use it, and it
// logs only to the data folder's logs.
package main

import (
	_ "embed"
	"os"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/cli"
)

// version is set at build time: -ldflags "-X main.version=<version>".
var version = "dev"

//go:embed ikemen-host.desktop
var desktopFile []byte

func main() {
	os.Exit(cli.Main(os.Args[1:], cli.DefaultEnv(version, desktopFile)))
}
