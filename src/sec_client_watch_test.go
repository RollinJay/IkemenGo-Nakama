package main

import "testing"

// Direct watch links are off unless the player turned Netplay.DirectWatch
// on: a link tells each side the other's IP addresses, so by default a
// playing host serves no watcher directly and a watcher opens no link (the
// match comes through the lobby's relay).
func TestWatchLinksOffByDefault(t *testing.T) {
	prevAllowed, prevCfg := watchLinksAllowed, sys.cfg.Netplay.DirectWatch
	t.Cleanup(func() { watchLinksAllowed, sys.cfg.Netplay.DirectWatch = prevAllowed, prevCfg })
	watchLinksAllowed = func() bool { return sys.cfg.Netplay.DirectWatch }
	sys.cfg.Netplay.DirectWatch = false

	host, _ := watchTestClient(t, "host")
	if _, ok := host.watchP2P.mayServe("watcher"); ok {
		t.Error("host serves a watch link with DirectWatch off")
	}
	viewer, _ := watchTestClient(t, "watcher")
	if err := viewer.watchP2P.StartWatchLink("host"); err == nil {
		t.Error("watcher opened a watch link with DirectWatch off")
	}
	viewer.watchP2P.StopWatchLink()

	sys.cfg.Netplay.DirectWatch = true
	if _, ok := host.watchP2P.mayServe("watcher"); !ok {
		t.Error("host does not serve a watch link with DirectWatch on")
	}
}
