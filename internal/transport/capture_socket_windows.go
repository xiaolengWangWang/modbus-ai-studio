//go:build windows

package transport

import (
	"fmt"
	"golang.org/x/sys/windows"
	"net"
	"unsafe"
)

func captureInterface(i *net.Interface) (string, error) {
	if i.Flags&net.FlagLoopback != 0 {
		return `\Device\NPF_Loopback`, nil
	}
	size := uint32(15000)
	for {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, 0, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return "", err
		}
		for a := first; a != nil; a = a.Next {
			if a.IfIndex == uint32(i.Index) || a.Ipv6IfIndex == uint32(i.Index) {
				return `\Device\NPF_` + windows.BytePtrToString(a.AdapterName), nil
			}
		}
		return "", fmt.Errorf("找不到 Npcap 接口 %s", i.Name)
	}
}

// ConnectEx binds the socket after ControlContext returns. Select the local
// port from the live connection once DialContext succeeds.
func bindCaptureSocket(fd uintptr, ip net.IP, index int) (int, error) { return 0, nil }
