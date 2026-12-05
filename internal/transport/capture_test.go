package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type partialTransport struct{}

func (partialTransport) SetReadDeadline(time.Time) error { return nil }
func (partialTransport) Close() error                    { return nil }
func (partialTransport) Read(p []byte) (int, error) {
	return copy(p, []byte{2, 3}), io.ErrUnexpectedEOF
}
func (partialTransport) Write(p []byte) (int, error) { return 1, io.ErrShortWrite }

func TestCaptureSerialPartialIO(t *testing.T) {
	var got []CaptureRecord
	c := CaptureSerial(partialTransport{}, func(r CaptureRecord) { got = append(got, r) })
	p := []byte{1, 2, 3}
	if n, err := c.Write(p); n != 1 || err != io.ErrShortWrite {
		t.Fatalf("Write=%d,%v", n, err)
	}
	if n, err := c.Read(p); n != 2 || err != io.ErrUnexpectedEOF {
		t.Fatalf("Read=%d,%v", n, err)
	}
	clear(p)
	if len(got) != 2 || !bytes.Equal(got[0].Raw, []byte{1}) || !bytes.Equal(got[1].Raw, []byte{2, 3}) || got[0].Direction != "TX" || got[1].Direction != "RX" || got[1].Detail == "" {
		t.Fatal(got)
	}
}

func loopPacket(local, peer uint16) []byte {
	p := make([]byte, 44)
	p[4] = 0x45
	p[13] = 6
	copy(p[16:20], []byte{127, 0, 0, 1})
	copy(p[20:24], []byte{127, 0, 0, 1})
	binary.BigEndian.PutUint16(p[24:], local)
	binary.BigEndian.PutUint16(p[26:], peer)
	return p
}
func TestPcapRoundTripAndPortIsolation(t *testing.T) {
	var b bytes.Buffer
	ord := binary.LittleEndian
	var hdr [24]byte
	ord.PutUint32(hdr[:4], 0xa1b23c4d)
	ord.PutUint32(hdr[16:20], 65535)
	b.Write(hdr[:])
	var meta [16]byte
	for _, pair := range [][2]uint16{{12000, 502}, {13000, 502}, {502, 12000}} {
		ord.PutUint32(meta[:4], 12345)
		ord.PutUint32(meta[4:8], 456)
		ord.PutUint32(meta[8:12], 44)
		ord.PutUint32(meta[12:16], 50)
		b.Write(meta[:])
		b.Write(loopPacket(pair[0], pair[1]))
	}
	ip := net.IPv4(127, 0, 0, 1)
	var got []CaptureRecord
	g := pendingFlow{peer: &net.TCPAddr{IP: ip, Port: 502}, sink: func(r CaptureRecord) { got = append(got, r) }}
	if err := readCapture(&b, &net.TCPAddr{IP: ip}, g.record, func() {}); err != io.EOF {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatal("unattributed network data emitted")
	}
	g.confirm(&net.TCPAddr{IP: ip, Port: 12000})
	if len(got) != 2 || got[0].Direction != "TX" || got[1].Direction != "RX" || got[1].OriginalLength != 50 || got[0].Time.Nanosecond() != 456 || !bytes.Equal(got[0].Raw, loopPacket(12000, 502)) {
		t.Fatal(got)
	}
}

func TestMain(m *testing.M) {
	switch os.Getenv("MODBUS_TEST_PCAP_HELPER") {
	case "denied":
		fmt.Fprintln(os.Stderr, "capture permission denied")
		os.Exit(1)
	case "interrupted":
		fmt.Fprintln(os.Stderr, "listening on loopback")
		time.Sleep(50 * time.Millisecond)
		os.Exit(1)
	case "slow":
		time.Sleep(5 * time.Second)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func TestDialCapturedTCPFallbackAndInterruption(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("helper uses a Unix executable symlink")
	}
	for _, tc := range []struct{ name, want string }{
		{"denied", "permission denied"}, {"interrupted", "已中断"}, {"slow", "就绪超时"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(exe, filepath.Join(dir, "tcpdump")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("MODBUS_TEST_PCAP_HELPER", tc.name)
			t.Setenv("PATH", dir)
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			done := make(chan error, 1)
			go func() {
				conn, err := l.Accept()
				if err == nil {
					defer conn.Close()
					var p [3]byte
					_, err = io.ReadFull(conn, p[:])
					if err == nil {
						_, err = conn.Write(p[:])
					}
				}
				done <- err
			}()
			var mu sync.Mutex
			var got []CaptureRecord
			ended := make(chan struct{}, 1)
			c, err := DialCapturedTCP(context.Background(), l.Addr().String(), 6*time.Second, func(r CaptureRecord) {
				mu.Lock()
				defer mu.Unlock()
				got = append(got, r)
				if strings.Contains(r.Detail, "已中断") {
					ended <- struct{}{}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "interrupted" {
				select {
				case <-ended:
				case <-time.After(3 * time.Second):
					t.Fatal("missing capture interruption")
				}
			}
			p := []byte{1, 2, 3}
			if _, err = c.Write(p); err != nil {
				t.Fatal(err)
			}
			if _, err = io.ReadFull(c, p); err != nil {
				t.Fatal(err)
			}
			if err = c.Close(); err != nil {
				t.Fatal(err)
			}
			if err = <-done; err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			var app []CaptureRecord
			var status strings.Builder
			for _, r := range got {
				if r.Layer == "APP" {
					app = append(app, r)
				} else {
					status.WriteString(r.Detail)
				}
			}
			if !strings.Contains(status.String(), tc.want) || len(app) != 2 || app[0].Direction != "TX" || app[1].Direction != "RX" || !bytes.Equal(app[1].Raw, p) {
				t.Fatalf("capture %+v", got)
			}
		})
	}
}

func TestReadCaptureRejectsOversizedFrame(t *testing.T) {
	b := make([]byte, 40)
	o := binary.LittleEndian
	o.PutUint32(b, 0xa1b2c3d4)
	o.PutUint32(b[32:], 1<<30)
	o.PutUint32(b[36:], 1<<30)
	err := readCapture(bytes.NewReader(b), &net.TCPAddr{}, func(CaptureRecord) { t.Fatal("unexpected packet") }, func() {})
	if err == nil || errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}
