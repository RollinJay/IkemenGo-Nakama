package supervisor

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const tcpTableOwnerPIDListener = 3 // TCP_TABLE_OWNER_PID_LISTENER

// listenerTable returns GetExtendedTcpTable's listener table of family (AF_INET, AF_INET6).
func listenerTable(family uint32) ([]byte, error) {
	if err := procGetExtendedTcpTable.Find(); err != nil {
		return nil, err
	}
	size := uint32(16 << 10)
	for range 8 {
		buf := make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0,
			uintptr(family), tcpTableOwnerPIDListener, 0)
		switch windows.Errno(r) {
		case 0:
			return buf, nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += 4 << 10
			continue
		default:
			return nil, windows.Errno(r)
		}
	}
	return nil, errors.New("the TCP table keeps growing")
}

// checkListenerOwner checks that every IPv4 and IPv6 listener on port belongs to pid, and that
// there is one (see listener.go).
func checkListenerOwner(port, pid int) error {
	var owners []int
	for _, fam := range []struct {
		af uint32
		v6 bool
	}{{windows.AF_INET, false}, {windows.AF_INET6, true}} {
		buf, err := listenerTable(fam.af)
		if err != nil {
			return err
		}
		pids, err := tableListenerPIDs(buf, fam.v6, port)
		if err != nil {
			return err
		}
		owners = append(owners, pids...)
	}
	return ownersError(port, pid, owners)
}
