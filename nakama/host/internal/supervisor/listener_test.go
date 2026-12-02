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
