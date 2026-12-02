package supervisor

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// A TCP port is checked by binding it before a child starts (checkFree), but another local
// user can bind it in the moment between that check and the child's own bind. On Linux and
// macOS that only makes the child's start fail (a more specific bind next to another user's
// listener is refused there, and PostgreSQL uses a private Unix socket). Windows lets a
// specific address be bound next to another program's wildcard listener, so there the
// owner of every listener on the port is checked after the child started: all of them must
// be the child (checkListenerOwner).

// Rows of GetExtendedTcpTable with TCP_TABLE_OWNER_PID_LISTENER: MIB_TCPROW_OWNER_PID (six
// DWORDs: state, local address, local port, remote address, remote port, pid) and
// MIB_TCP6ROW_OWNER_PID (16-byte address, scope id, port, 16-byte remote address, scope id,
// port, state, pid). Ports are in network byte order in the low 16 bits; everything else is
// in host (little-endian) order.
const (
	tcpRowSize  = 24
	tcp6RowSize = 56
)

// tableListenerPIDs returns the pids of the listeners on port in a MIB_TCPTABLE_OWNER_PID
// (v6 false) or MIB_TCP6TABLE_OWNER_PID (v6 true).
func tableListenerPIDs(buf []byte, v6 bool, port int) ([]int, error) {
	if len(buf) < 4 {
		return nil, errors.New("short TCP table")
	}
	n := int(binary.LittleEndian.Uint32(buf))
	rowSize, portOff, pidOff := tcpRowSize, 8, 20
	if v6 {
		rowSize, portOff, pidOff = tcp6RowSize, 20, 52
	}
	if n < 0 || n > (len(buf)-4)/rowSize {
		return nil, errors.New("TCP table larger than its buffer")
	}
	var pids []int
	for i := 0; i < n; i++ {
		row := buf[4+i*rowSize : 4+(i+1)*rowSize]
		p := int(binary.BigEndian.Uint16(row[portOff : portOff+2]))
		if p == port {
			pids = append(pids, int(binary.LittleEndian.Uint32(row[pidOff:pidOff+4])))
		}
	}
	return pids, nil
}

// ownersError checks the pids listening on port: there must be one, and every one must be pid.
func ownersError(port, pid int, owners []int) error {
	if len(owners) == 0 {
		return fmt.Errorf("nothing listens on port %d", port)
	}
	for _, o := range owners {
		if o != pid {
			return fmt.Errorf("another program (pid %d) listens on port %d too; stopped so that it gets no connections", o, port)
		}
	}
	return nil
}
