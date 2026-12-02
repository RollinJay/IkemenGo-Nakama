// Package itest is the integration test of ikemen-host (spec §7.2): the real program, with
// real PostgreSQL, Nakama and Caddy from the programs manifest, as a creator and a regional
// host on this computer, on the fixed test ports only. It runs with
//
//	IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1 [IKEMEN_HOST_PROGRAMS_CACHE=<dir>] go test -v -run TestLive ./nakama/host/internal/itest
//
// The flow: setup creator (answers file) -> run -> invite -> setup join -> run -> reply ->
// approve -> the signed list Caddy serves, verified the way a game verifies it (VerifyList with
// the anchors of the game's servers.json) -> the regional host's mirror sees its approval; then
// a list-only creator run that starts no server. Names are *.ikemen.test, mapped to 127.0.0.1
// through the test-only IKEMEN_HOST_TEST_RESOLVE, and certificates come from each Caddy's
// local CA (tls internal): no real DNS, ACME or router is used. The production ports are
// snapshotted before and after and must not change.
package itest
