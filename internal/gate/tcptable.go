package gate

import (
	"encoding/binary"
	"errors"
	"net"
)

// Layouts of iphlpapi's GetExtendedTcpTable with TCP_TABLE_OWNER_PID_CONNECTIONS
// (tcpmib.h): a DWORD count, then the rows. Every DWORD is little-endian in
// memory; addresses and ports are in network byte order.
const (
	tcp4RowSize = 24 // MIB_TCPROW_OWNER_PID: state, local addr, local port, remote addr, remote port, pid
	tcp6RowSize = 56 // MIB_TCP6ROW_OWNER_PID: local addr[16], scope, port, remote addr[16], scope, port, state, pid

	tcpStateEstablished = 5 // MIB_TCP_STATE_ESTAB
)

var errTCPTable = errors.New("TCP table truncated")

// netPort reads a port stored in network byte order in a DWORD's low bytes.
func netPort(b []byte) int { return int(b[0])<<8 | int(b[1]) }

// ParseTCP4Table returns the established connections to SSHPort in an
// IPv4 table.
func ParseTCP4Table(buf []byte) ([]TCPConn, error) {
	if len(buf) < 4 {
		return nil, errTCPTable
	}
	n := int(binary.LittleEndian.Uint32(buf))
	if n < 0 || len(buf) < 4+n*tcp4RowSize {
		return nil, errTCPTable
	}
	var out []TCPConn
	for i := 0; i < n; i++ {
		r := buf[4+i*tcp4RowSize:]
		state := binary.LittleEndian.Uint32(r[0:])
		if state != tcpStateEstablished || netPort(r[8:]) != SSHPort {
			continue
		}
		out = append(out, TCPConn{Remote: net.IP(r[12:16]).String(), Port: netPort(r[16:])})
	}
	return out, nil
}

// ParseTCP6Table returns the established connections to SSHPort in an
// IPv6 table.
func ParseTCP6Table(buf []byte) ([]TCPConn, error) {
	if len(buf) < 4 {
		return nil, errTCPTable
	}
	n := int(binary.LittleEndian.Uint32(buf))
	if n < 0 || len(buf) < 4+n*tcp6RowSize {
		return nil, errTCPTable
	}
	var out []TCPConn
	for i := 0; i < n; i++ {
		r := buf[4+i*tcp6RowSize:]
		state := binary.LittleEndian.Uint32(r[48:])
		if state != tcpStateEstablished || netPort(r[20:]) != SSHPort {
			continue
		}
		remote := make(net.IP, 16)
		copy(remote, r[24:40])
		out = append(out, TCPConn{Remote: NormalizeIP(remote.String()), Port: netPort(r[44:])})
	}
	return out, nil
}
