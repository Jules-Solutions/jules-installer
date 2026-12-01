//go:build windows

package gate

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const tcpTableOwnerPIDConnections = 4 // TCP_TABLE_OWNER_PID_CONNECTIONS

// tcpTable reads one address family's TCP table.
func tcpTable(family uint32) ([]byte, error) {
	size := uint32(16 << 10)
	for try := 0; try < 4; try++ {
		buf := make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
			0, uintptr(family), tcpTableOwnerPIDConnections, 0)
		switch windows.Errno(r) {
		case windows.ERROR_SUCCESS:
			return buf[:size], nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += 4 << 10 // the table grew between the calls
			continue
		default:
			return nil, fmt.Errorf("GetExtendedTcpTable(%d): %w", family, windows.Errno(r))
		}
	}
	return nil, fmt.Errorf("GetExtendedTcpTable(%d): the table keeps growing", family)
}

// Conns reads the established inbound connections to port 22, IPv4 and
// IPv6. Counts are taken by length, never by an adapter property.
func (w *winSystem) Conns() ([]TCPConn, error) {
	b4, err := tcpTable(windows.AF_INET)
	if err != nil {
		return nil, err
	}
	c4, err := ParseTCP4Table(b4)
	if err != nil {
		return nil, err
	}
	b6, err := tcpTable(windows.AF_INET6)
	if err != nil {
		return nil, err
	}
	c6, err := ParseTCP6Table(b6)
	if err != nil {
		return nil, err
	}
	return append(c4, c6...), nil
}
