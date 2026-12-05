//go:build !windows

package transport

import (
	"net"
	"syscall"
)

func captureInterface(i *net.Interface) (string, error) { return i.Name, nil }

func bindCaptureSocket(fd uintptr, ip net.IP, index int) (int, error) {
	var sa syscall.Sockaddr
	if v := ip.To4(); v != nil {
		addr := &syscall.SockaddrInet4{}
		copy(addr.Addr[:], v)
		sa = addr
	} else {
		addr := &syscall.SockaddrInet6{}
		if ip.IsLinkLocalUnicast() {
			addr.ZoneId = uint32(index)
		}
		copy(addr.Addr[:], ip.To16())
		sa = addr
	}
	if err := syscall.Bind(int(fd), sa); err != nil {
		return 0, err
	}
	a, err := syscall.Getsockname(int(fd))
	if err != nil {
		return 0, err
	}
	switch a := a.(type) {
	case *syscall.SockaddrInet4:
		return a.Port, nil
	case *syscall.SockaddrInet6:
		return a.Port, nil
	}
	return 0, syscall.EINVAL
}
