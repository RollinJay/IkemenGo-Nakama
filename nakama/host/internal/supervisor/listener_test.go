package supervisor

import (
	"encoding/binary"
	"strings"
	"testing"
)

func tcpTable(v6 bool, rows [][2]int) []byte {
	size := tcpRowSize
	portOff, pidOff := 8, 20
	if v6 {
		size, portOff, pidOff = tcp6RowSize, 20, 52
	}
	b := make([]byte, 4+size*len(rows))
	binary.LittleEndian.PutUint32(b, uint32(len(rows)))
	for i, r := range rows {
		row := b[4+i*size:]
		binary.BigEndian.PutUint16(row[portOff:], uint16(r[0]))
		binary.LittleEndian.PutUint32(row[pidOff:], uint32(r[1]))
	}
	return b
}

func TestTableListenerPIDs(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		buf := tcpTable(v6, [][2]int{{17450, 100}, {5432, 7}, {17450, 666}})
		pids, err := tableListenerPIDs(buf, v6, 17450)
		if err != nil || len(pids) != 2 || pids[0] != 100 || pids[1] != 666 {
			t.Errorf("v6=%v: %v %v", v6, pids, err)
		}
		if _, err := tableListenerPIDs(buf[:len(buf)-1], v6, 17450); err == nil {
			t.Errorf("v6=%v: a truncated table was read", v6)
		}
	}
	if _, err := tableListenerPIDs([]byte{1}, false, 1); err == nil {
		t.Error("short table read")
	}
}

// TestOwnersError: a second listener of another program on the child's port (a specific
// 127.0.0.1 bind next to the child's wildcard, which Windows allows) stops the start.
func TestOwnersError(t *testing.T) {
	if err := ownersError(17450, 100, []int{100, 100}); err != nil {
		t.Errorf("own listeners refused: %v", err)
	}
	if err := ownersError(17450, 100, []int{100, 666}); err == nil || !strings.Contains(err.Error(), "666") {
		t.Errorf("a foreign listener passed: %v", err)
	}
	if err := ownersError(17450, 100, nil); err == nil {
		t.Error("no listener passed")
	}
}

func TestProcNetListenerUIDs(t *testing.T) {
	table := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:442A 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1 0 100 0 0 10 0
   1: 0100007F:442A 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1001        0 2 1 0 20 4 30 10 -1
   2: 00000000:442A 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1001        0 3 1 0 100 0 0 10 0
   3: 0100007F:1538 00000000:0000 0A 00000000:00000000 00:00000000 00000000   999        0 4 1 0 100 0 0 10 0
`
	uids, err := procNetListenerUIDs([]byte(table), 0x442A)
	if err != nil || len(uids) != 2 || uids[0] != 1000 || uids[1] != 1001 {
		t.Fatalf("%v %v", uids, err)
	}
	if err := uidsError(0x442A, 1000, uids); err == nil || !strings.Contains(err.Error(), "1001") {
		t.Errorf("another user's listener passed: %v", err)
	}
	if err := uidsError(0x442A, 1000, uids[:1]); err != nil {
		t.Errorf("own listener refused: %v", err)
	}
	if _, err := procNetListenerUIDs([]byte("h\n 0: 0100007F:ZZZZ 0 0A 0 0 0 1000\n"), 1); err == nil {
		t.Error("bad port read")
	}
}
