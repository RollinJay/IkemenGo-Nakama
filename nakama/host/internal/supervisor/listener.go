package supervisor

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A TCP port is checked by binding it before a child starts (checkFree), but another local
// user can bind it in the moment between that check and the child's own bind. On Linux and
// macOS that only makes the child's start fail (a more specific bind next to another user's
// listener is refused there, and PostgreSQL uses a private Unix socket). Windows lets a
// specific address be bound next to another program's wildcard listener, so there the
// owner of every listener on the port is checked after the child started: all of them must
// be the child (checkListenerOwner). On Linux a refused bind makes the child exit, but another
// user's listener could still answer the healthcheck first, so there every listener on the
// port must belong to this user (/proc/net/tcp).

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

// procNetListenerUIDs returns the uids of the listening sockets (state 0A) on port in a Linux
// /proc/net/tcp or /proc/net/tcp6 table.
func procNetListenerUIDs(table []byte, port int) ([]int, error) {
	var uids []int
	for i, line := range strings.Split(string(table), "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) == 0 {
			continue // the header, or the empty last line
		}
		if len(f) < 8 {
			return nil, errors.New("short /proc/net/tcp row")
		}
		if f[3] != "0A" {
			continue
		}
		_, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			return nil, errors.New("bad /proc/net/tcp address")
		}
		p, err := strconv.ParseUint(hexPort, 16, 16)
		if err != nil {
			return nil, errors.New("bad /proc/net/tcp port")
		}
		if int(p) != port {
			continue
		}
		uid, err := strconv.Atoi(f[7])
		if err != nil {
			return nil, errors.New("bad /proc/net/tcp uid")
		}
		uids = append(uids, uid)
	}
	return uids, nil
}

// uidsError checks the uids listening on port: each must be uid. Another user's listener on a
// child's port (bound in the moment between checkFree and the child's bind, so the child's own
// bind failed) would otherwise answer the healthcheck and get the players' traffic.
func uidsError(port, uid int, uids []int) error {
	for _, u := range uids {
		if u != uid {
			return fmt.Errorf("another user's program (uid %d) listens on port %d; stopped so that it gets no connections", u, port)
		}
	}
	return nil
}
