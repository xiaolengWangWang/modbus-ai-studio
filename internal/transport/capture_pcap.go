package transport

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// readCapture streams classic pcap. One record is emitted per captured frame, even if truncated.
func readCapture(r io.Reader, local *net.TCPAddr, sink CaptureSink, ready func()) error {
	var hdr [24]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	var order binary.ByteOrder = binary.BigEndian
	scale := int64(1000)
	switch binary.BigEndian.Uint32(hdr[:4]) {
	case 0xa1b2c3d4:
	case 0xa1b23c4d:
		scale = 1
	case 0xd4c3b2a1:
		order = binary.LittleEndian
	case 0x4d3cb2a1:
		order = binary.LittleEndian
		scale = 1
	default:
		return errors.New("抓包程序输出不是 pcap")
	}
	link := int(order.Uint32(hdr[20:24]) & 0xffff)
	ready()
	var meta [16]byte
	for {
		if _, err := io.ReadFull(r, meta[:]); err != nil {
			return err
		}
		n, orig := order.Uint32(meta[8:12]), order.Uint32(meta[12:16])
		if n > 4<<20 || n > orig {
			return fmt.Errorf("无效的 pcap 包长度 %d/%d", n, orig)
		}
		raw := make([]byte, int(n))
		if _, err := io.ReadFull(r, raw); err != nil {
			return err
		}
		t := time.Unix(int64(order.Uint32(meta[0:4])), int64(order.Uint32(meta[4:8]))*scale)
		sink(CaptureRecord{Time: t, Layer: "NETWORK", Direction: frameDirection(raw, link, local), Raw: raw, OriginalLength: int(orig), LinkType: link})
	}
}

func frameDirection(frame []byte, link int, local *net.TCPAddr) string {
	src, _, port, _, ok := frameEndpoints(frame, link)
	if !ok {
		return ""
	}
	if src.Equal(local.IP) && port == local.Port {
		return "TX"
	}
	return "RX"
}

func frameEndpoints(frame []byte, link int) (src, dst net.IP, sport, dport int, ok bool) {
	offset := 0
	switch link {
	case 0, 108:
		offset = 4 // BSD loopback
	case 1:
		offset = 14
		for len(frame) >= offset && (binary.BigEndian.Uint16(frame[offset-2:offset]) == 0x8100 || binary.BigEndian.Uint16(frame[offset-2:offset]) == 0x88a8) {
			offset += 4
		}
	case 113:
		offset = 16 // Linux cooked
	case 276:
		offset = 20
	case 101, 228, 229: // raw IP
	default:
		return
	}
	if len(frame) <= offset {
		return
	}
	ip := frame[offset:]

	var tcp int
	switch ip[0] >> 4 {
	case 4:
		if len(ip) < 20 || ip[9] != 6 {
			return
		}
		if binary.BigEndian.Uint16(ip[6:8])&0x1FFF != 0 {
			return
		}
		src, dst = ip[12:16], ip[16:20]
		tcp = int(ip[0]&0xf) * 4
		if tcp < 20 {
			return
		}
	case 6:
		if len(ip) < 40 || ip[6] != 6 {
			return
		}
		src, dst = ip[8:24], ip[24:40]
		tcp = 40
	default:
		return
	}
	if len(ip) < tcp+4 {
		return
	}
	return src, dst, int(binary.BigEndian.Uint16(ip[tcp:])), int(binary.BigEndian.Uint16(ip[tcp+2:])), true
}

// Windows assigns the local TCP port after Dialer's ControlContext. Buffer only
// until it is known, then inspect the complete tuple before emitting any data.
type pendingFlow struct {
	mu          sync.Mutex
	local, peer *net.TCPAddr
	sink        CaptureSink
	pending     []CaptureRecord
	bytes       int
	sawGap      bool
}

func (g *pendingFlow) record(rec CaptureRecord) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.local != nil {
		g.emit(rec)
		return
	}
	if len(g.pending) >= 512 || g.bytes+len(rec.Raw) > 2<<20 {
		if !g.sawGap {
			g.sink.status("握手暂存队列已满，网络抓包可能不完整")
			g.sawGap = true
		}
		return
	}
	g.pending = append(g.pending, rec)
	g.bytes += len(rec.Raw)
}
func (g *pendingFlow) confirm(addr *net.TCPAddr) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.local = addr
	for _, rec := range g.pending {
		g.emit(rec)
	}
	g.pending = nil
}
func (g *pendingFlow) emit(rec CaptureRecord) {
	src, dst, sp, dp, ok := frameEndpoints(rec.Raw, rec.LinkType)
	if !ok {
		if !g.sawGap {
			g.sink.status("网络包头无法识别，抓包不完整")
			g.sawGap = true
		}
		return
	}
	switch {
	case src.Equal(g.local.IP) && sp == g.local.Port && dst.Equal(g.peer.IP) && dp == g.peer.Port:
		rec.Direction = "TX"
	case dst.Equal(g.local.IP) && dp == g.local.Port && src.Equal(g.peer.IP) && sp == g.peer.Port:
		rec.Direction = "RX"
	default:
		return
	}
	g.sink(rec)
}
