package applet

import (
	"net"
	"net/netip"
	"os"
	"syscall"
)

// Linux <linux/in.h>: IP_MULTICAST_ALL = 49 (missing from Go's frozen syscall
// package on linux/amd64 even though present on linux/arm64).
const ipMulticastAll = 49

// Bind the destination group itself. A wildcard bind can mix different
// channels sharing a port, or even pick up unrelated unicast datagrams.
func join(name string, group netip.AddrPort) (source, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "multicast")
	defer f.Close()
	if err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		return nil, err
	}
	if err = syscall.SetsockoptInt(fd, syscall.IPPROTO_IP, ipMulticastAll, 0); err != nil {
		return nil, err
	}
	ip := group.Addr().As4()
	if err = syscall.Bind(fd, &syscall.SockaddrInet4{Port: int(group.Port()), Addr: ip}); err != nil {
		return nil, err
	}
	req := syscall.IPMreqn{Multiaddr: ip, Ifindex: int32(iface.Index)}
	if err = syscall.SetsockoptIPMreqn(fd, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &req); err != nil {
		return nil, err
	}
	conn, err := net.FilePacketConn(f)
	if err != nil {
		return nil, err
	}
	udp := conn.(*net.UDPConn)
	_ = udp.SetReadBuffer(512 << 10)
	return udp, nil
}
