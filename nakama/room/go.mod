module github.com/ikemen-engine/Ikemen-GO/nakama/room

go 1.27.3

require (
	github.com/Arceliar/ironwood v0.0.0-20261023231900-0712eccbb962
	github.com/ikemen-engine/Ikemen-GO v0.0.0
	github.com/tailscale/wireguard-go v0.0.0-20261204003109-5d2f71d36889
	github.com/yggdrasil-network/yggdrasil-go v0.5.15
	github.com/yuin/gopher-lua v1.1.2
	golang.org/x/crypto v0.59.0
	golang.org/x/net v0.63.0
	gvisor.dev/gvisor v0.0.0-20261117040555-0303b2605d5e
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/Arceliar/phony v0.0.0-20220903101357-530938a4b13d // indirect
	github.com/bits-and-blooms/bitset v1.26.0 // indirect
	github.com/bits-and-blooms/bloom/v3 v3.7.1 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/gologme/log v1.3.0 // indirect
	github.com/google/btree v1.1.3 // indirect
	github.com/quic-go/quic-go v0.64.1 // indirect
	golang.org/x/exp v0.0.0-20261117202309-7a49493bfd90 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
)

// The parts of the engine's module that a room uses: src/portmap and the
// server modules (nakama/modules).
replace github.com/ikemen-engine/Ikemen-GO => ../..
