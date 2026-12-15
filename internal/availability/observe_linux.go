package availability

import (
	"context"
	"encoding/binary"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Exact INET_DIAG lookup (never NLM_F_DUMP). One client tuple only.
// Missing connection, a short TCP_INFO or a changed socket cookie is unknown.
func socket(client netip.AddrPort, local netip.AddrPort) (uint64, uint64, bool) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return 0, 0, false
	}
	defer unix.Close(fd)
	timeout := unix.NsecToTimeval(int64(250 * time.Millisecond))
	if unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout) != nil {
		return 0, 0, false
	}
	var request [16 + 56]byte // nlmsghdr + inet_diag_req_v2
	bo := binary.NativeEndian
	bo.PutUint32(request[:], uint32(len(request)))
	bo.PutUint16(request[4:], unix.SOCK_DIAG_BY_FAMILY)
	bo.PutUint16(request[6:], unix.NLM_F_REQUEST)
	request[16] = unix.AF_INET
	if local.Addr().Is6() {
		request[16] = unix.AF_INET6
	}
	request[17], request[18] = unix.IPPROTO_TCP, 2 // INET_DIAG_INFO
	bo.PutUint32(request[20:], 2)                  // established
	binary.BigEndian.PutUint16(request[24:], local.Port())
	binary.BigEndian.PutUint16(request[26:], client.Port())
	copy(request[28:44], local.Addr().AsSlice())
	copy(request[44:60], client.Addr().AsSlice())
	bo.PutUint64(request[64:], ^uint64(0))
	if unix.Sendto(fd, request[:], 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
		return 0, 0, false
	}
	var buf [4096]byte
	n, from, err := unix.Recvfrom(fd, buf[:], 0)
	addr, ok := from.(*unix.SockaddrNetlink)
	if err != nil || !ok || addr.Pid != 0 || n < 88 || int(bo.Uint32(buf[:])) != n || bo.Uint16(buf[4:]) != unix.SOCK_DIAG_BY_FAMILY || buf[17] != 1 {
		return 0, 0, false
	}
	cookie := bo.Uint64(buf[60:68])
	for i := 16 + 72; i+4 <= n; {
		length := int(bo.Uint16(buf[i:]))
		if length < 4 || i+length > n {
			break
		}
		const off = 4 + int(unsafe.Offsetof(unix.TCPInfo{}.Bytes_received))
		if bo.Uint16(buf[i+2:]) == 2 && length >= off+8 {
			return cookie, bo.Uint64(buf[i+off:]), true
		}
		i += (length + 3) &^ 3
	}
	return 0, 0, false
}

func observe(ctx context.Context, client netip.AddrPort, local netip.Addr) string {
	var first uint64
	for i := 0; i < 2; i++ {
		cookie, received, ok := socket(client, netip.AddrPortFrom(local, 443))
		if !ok || i > 0 && first != cookie {
			return "unknown"
		}
		if received > 0 {
			return "received"
		}
		first = cookie
		if i == 0 {
			select {
			case <-ctx.Done():
				return "unknown"
			case <-time.After(1400 * time.Millisecond):
			}
		}
	}
	return "zero"
}
