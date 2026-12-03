package messages_test

import (
	"math/rand"
	"testing"

	messages "github.com/ikemen-engine/ggpo/internal/messages"
)

func validInputPacket() *messages.InputPacket {
	p := messages.NewUDPMessage(messages.InputMsg).(*messages.InputPacket)
	p.PeerConnectStatus = []messages.UdpConnectStatus{{LastFrame: 3}, {LastFrame: 4}}
	p.StartFrame = 5
	p.AckFrame = 2
	p.InputSize = 4
	p.Bits = []byte{1, 2, 3, 4, 5, 6, 7, 8}
	return p
}

// Every packet type still decodes from exactly the bytes it encodes to
// (Udp.Read now passes only the bytes received).
func TestDecodeExactBytes(t *testing.T) {
	for _, typ := range []messages.UDPMessageType{
		messages.SyncRequestMsg, messages.SyncReplyMsg, messages.QualityReportMsg,
		messages.QualityReplyMsg, messages.KeepAliveMsg, messages.InputAckMsg,
	} {
		msg := messages.NewUDPMessage(typ)
		if _, err := messages.DecodeMessageBinary(msg.ToBytes()); err != nil {
			t.Errorf("type %d: %v", typ, err)
		}
	}
	in := validInputPacket()
	got, err := messages.DecodeMessageBinary(in.ToBytes())
	if err != nil {
		t.Fatalf("input packet: %v", err)
	}
	gp := got.(*messages.InputPacket)
	if len(gp.PeerConnectStatus) != 2 || gp.PeerConnectStatus[1].LastFrame != 4 ||
		gp.StartFrame != 5 || gp.InputSize != 4 || string(gp.Bits) != string(in.Bits) {
		t.Fatalf("input packet decoded wrong: %#v", gp)
	}
}

// A connect-status count of 0 used to panic (index out of range) in the
// reader goroutine and stop the game.
func TestInputPacketZeroStatusCountRefused(t *testing.T) {
	buf := validInputPacket().ToBytes()
	buf[5] = 0
	if _, err := messages.DecodeMessageBinary(buf); err == nil {
		t.Fatal("count 0 accepted")
	}
	buf[5] = messages.UDPMsgMaxPlayers + 1
	if _, err := messages.DecodeMessageBinary(buf); err == nil {
		t.Fatal("count above the player limit accepted")
	}
}

func TestInputPacketBadSizesRefused(t *testing.T) {
	// Bits length larger than the packet.
	buf := validInputPacket().ToBytes()
	// Header (5), count (1), 2 statuses (10), then 16 bytes up to the bits' length.
	buf[6+2*5+16] = 200
	if _, err := messages.DecodeMessageBinary(buf); err == nil {
		t.Fatal("bits length past the end accepted")
	}
	// Input size 0 with bits.
	p := validInputPacket()
	p.InputSize = 0
	if _, err := messages.DecodeMessageBinary(p.ToBytes()); err == nil {
		t.Fatal("input size 0 accepted")
	}
	// Bits not a whole number of inputs.
	p = validInputPacket()
	p.InputSize = 3
	if _, err := messages.DecodeMessageBinary(p.ToBytes()); err == nil {
		t.Fatal("partial input accepted")
	}
}

// Truncated and random packets give errors, never panics.
func TestDecodeMalformedNeverPanics(t *testing.T) {
	good := validInputPacket().ToBytes()
	for n := 0; n <= len(good); n++ {
		_, _ = messages.DecodeMessageBinary(good[:n])
	}
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		b := make([]byte, r.Intn(64))
		r.Read(b)
		if len(b) > 4 {
			b[4] = byte(1 + r.Intn(7))
		}
		_, _ = messages.DecodeMessageBinary(b)
	}
}
