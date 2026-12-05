package transport

import (
	"context"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// CaptureRecord contains either the bytes observed at one layer or a capture status.
type CaptureRecord struct {
	Time                     time.Time
	Layer, Direction, Detail string
	Raw                      []byte
	LinkType, OriginalLength int
}
type CaptureSink func(CaptureRecord)

func (s CaptureSink) status(detail string) {
	s(CaptureRecord{Time: time.Now(), Layer: "STATUS", Detail: detail})
}

type observedIO struct {
	modbus.Transport
	sink CaptureSink
}

func (c observedIO) emit(direction string, p []byte, n int, err error) {
	if n == 0 && err == nil {
		return
	}
	rec := CaptureRecord{Time: time.Now(), Layer: "APP", Direction: direction, Raw: append([]byte(nil), p[:n]...), OriginalLength: n}
	if err != nil {
		rec.Detail = err.Error()
	}
	c.sink(rec)
}
func (c observedIO) Read(p []byte) (int, error) {
	n, err := c.Transport.Read(p)
	c.emit("RX", p, n, err)
	return n, err
}
func (c observedIO) Write(p []byte) (int, error) {
	n, err := c.Transport.Write(p)
	c.emit("TX", p, n, err)
	return n, err
}

// CaptureSerial observes actual successful bytes, including partial I/O before an error.
func CaptureSerial(p modbus.Transport, sink CaptureSink) modbus.Transport {
	if sink == nil {
		return p
	}
	return observedIO{p, sink}
}

type observedConn struct {
	net.Conn
	io   observedIO
	end  func()
	once sync.Once
	err  error
}

func (c *observedConn) Read(p []byte) (int, error)  { return c.io.Read(p) }
func (c *observedConn) Write(p []byte) (int, error) { return c.io.Write(p) }
func (c *observedConn) Close() error {
	c.once.Do(func() {
		c.err = c.Conn.Close()
		if c.end != nil {
			c.end()
		}
	})
	return c.err
}

// DialCapturedTCP installs a socket-specific capture filter before connect(2).
// Backend startup and capture errors do not replace the device connection's result.
func DialCapturedTCP(ctx context.Context, address string, timeout time.Duration, sink CaptureSink) (net.Conn, error) {
	if sink == nil {
		return DialTCP(ctx, address, timeout)
	}
	d := net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	var lock sync.Mutex
	var active []*packetCapture
	var finished bool
	program, err := captureProgram()
	if err != nil {
		sink.status("网络抓包不可用，仅记录应用层：" + err.Error())
	} else {
		d.ControlContext = func(ctx context.Context, network, peer string, socket syscall.RawConn) error {
			lock.Lock()
			defer lock.Unlock()
			if finished || ctx.Err() != nil {
				return nil
			}
			pc, err := captureSocket(ctx, program, network, peer, socket, sink)
			if err != nil {
				sink.status("网络抓包不可用，仅记录应用层：" + err.Error())
			} else {
				active = append(active, pc)
			}
			return nil
		}
	}
	conn, err := d.DialContext(ctx, "tcp", address)
	lock.Lock()
	finished = true
	lock.Unlock()
	var kept *packetCapture
	for _, pc := range active {
		if err == nil && conn.RemoteAddr().String() == pc.peer.String() && (pc.local.Port == 0 || conn.LocalAddr().String() == pc.local.String()) {
			if pc.gate != nil {
				pc.gate.confirm(conn.LocalAddr().(*net.TCPAddr))
			}
			kept = pc
		} else {
			if pc.gate != nil {
				sink.status("未能确认拨号端口，本次尝试的网络握手采集不完整")
			}
			pc.finish(true)
		}
	}
	if err != nil {
		return nil, err
	}
	c := &observedConn{Conn: conn, io: observedIO{conn, sink}}
	if kept != nil {
		c.end = func() { kept.finish(true) }
	}
	return c, nil
}

func captureSocket(ctx context.Context, program, network, address string, socket syscall.RawConn, sink CaptureSink) (*packetCapture, error) {
	peer, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		return nil, err
	}
	route, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: peer.IP, Port: peer.Port, Zone: peer.Zone})
	if err != nil {
		return nil, err
	}
	src := route.LocalAddr().(*net.UDPAddr)
	route.Close()
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var iface *net.Interface
	for i := range ifaces {
		if src.Zone != "" && ifaces[i].Name != src.Zone {
			continue
		}
		addrs, _ := ifaces[i].Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(src.IP) {
				iface = &ifaces[i]
				break
			}
		}
		if iface != nil {
			break
		}
	}
	if iface == nil {
		return nil, fmt.Errorf("找不到 %v 对应的网卡", src.IP)
	}
	// Traffic to a local non-loopback address also traverses loopback on Unix.
	if src.IP.Equal(peer.IP) {
		for i := range ifaces {
			if ifaces[i].Flags&net.FlagLoopback != 0 {
				iface = &ifaces[i]
				break
			}
		}
	}
	dev, err := captureInterface(iface)
	if err != nil {
		return nil, err
	}
	local := &net.TCPAddr{IP: src.IP, Zone: src.Zone}
	var bindErr error
	err = socket.Control(func(fd uintptr) { local.Port, bindErr = bindCaptureSocket(fd, src.IP, iface.Index) })
	if err != nil {
		return nil, err
	}
	if bindErr != nil {
		return nil, bindErr
	}
	return startCapture(ctx, program, dev, local, peer, sink)
}
