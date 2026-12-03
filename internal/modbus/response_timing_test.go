package modbus

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestResponseTimingForMatchedResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pdu    []byte
		status Status
	}{
		{"normal", []byte{3, 4, 0, 7, 0, 8}, StatusSuccess},
		{"exception", []byte{0x83, 2}, StatusException},
		{"nonstandard", []byte{0x89, 0, 8, 0, 2}, StatusNonstandard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, packets := echoServer(t, Options{Timeout: time.Second}, func(id uint16, unit byte, pdu []byte) [][]byte {
				time.Sleep(10 * time.Millisecond)
				return [][]byte{EncodeADU(ModeTCP, unit, id, tc.pdu)}
			})
			_, _ = c.Do(context.Background(), Request{Slave: 1, Function: FuncReadHoldingRegisters, Address: 8, Quantity: 2})
			for _, p := range *packets {
				if p.Status == tc.status {
					if p.RTT <= 0 {
						t.Fatalf("missing RTT: %+v", p)
					}
					return
				}
			}
			t.Fatalf("missing status %s: %+v", tc.status, *packets)
		})
	}
}

func TestBadCRCRecordsReceiveElapsed(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	var packets []Packet
	c := NewClient(client, Options{Mode: ModeRTU, Timeout: time.Second, Observer: ObserverFunc(func(p Packet) { packets = append(packets, p) })})
	go func() {
		request := make([]byte, 8)
		if _, err := io.ReadFull(server, request); err != nil {
			return
		}
		_, _ = server.Write([]byte{1, 3, 2, 0, 7, 0, 0})
	}()
	_, _ = c.Do(context.Background(), read1)
	for _, p := range packets {
		if p.Status == StatusCRCError {
			if p.RTT <= 0 {
				t.Fatalf("missing elapsed: %+v", p)
			}
			return
		}
	}
	t.Fatalf("missing CRC error: %+v", packets)
}

func TestKnownLateFrameHasOwnTiming(t *testing.T) {
	c, packets := slowServer(t, Options{Timeout: 50 * time.Millisecond, Guard: 120 * time.Millisecond}, func(uint16) time.Duration { return 90 * time.Millisecond })
	_, _ = c.Do(context.Background(), read1)
	for _, p := range packets() {
		if p.Status == StatusLate {
			late, ok := p.Err.(*LateError)
			if !ok || late.Elapsed <= 0 || p.RTT != late.Elapsed || late.Elapsed != late.Max {
				t.Fatalf("late timing: %+v", p)
			}
			if p.RequestID != late.Request.RequestID || p.TxID != late.Request.TxID || p.Slave != late.Request.Slave || p.Function != late.Request.Function || p.Address != late.Request.Address || p.Count != late.Request.Count {
				t.Fatalf("late frame has wrong owner: %+v", p)
			}
			return
		}
	}
	t.Fatal("missing late frame")
}

func TestLateDuringNextRequestKeepsOriginalIdentity(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	var mu sync.Mutex
	var packets []Packet
	c := NewClient(client, Options{Mode: ModeTCP, Timeout: 50 * time.Millisecond, Guard: 10 * time.Millisecond, Observer: ObserverFunc(func(p Packet) {
		mu.Lock()
		packets = append(packets, p)
		mu.Unlock()
	})})
	serverDone := make(chan error, 1)
	go func() {
		readRequest := func() ([]byte, error) {
			head := make([]byte, 7)
			if _, err := io.ReadFull(server, head); err != nil {
				return nil, err
			}
			pdu := make([]byte, int(binary.BigEndian.Uint16(head[4:]))-1)
			if _, err := io.ReadFull(server, pdu); err != nil {
				return nil, err
			}
			return head, nil
		}
		first, err := readRequest()
		if err != nil {
			serverDone <- err
			return
		}
		second, err := readRequest() // The first reply is released only after the next request arrives.
		if err != nil {
			serverDone <- err
			return
		}
		for _, head := range [][]byte{first, second} {
			adu := EncodeADU(ModeTCP, head[6], binary.BigEndian.Uint16(head), []byte{byte(FuncReadHoldingRegisters), 2, 0, 1})
			if _, err := server.Write(adu); err != nil {
				serverDone <- err
				return
			}
		}
		serverDone <- nil
	}()
	first := read1
	first.Address = 7
	_, _ = c.Do(context.Background(), first)
	second := read1
	second.Address, second.Timeout = 20, time.Second
	_, err := c.Do(context.Background(), second)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range packets {
		if p.Status == StatusLate {
			if p.RequestID != 1 || p.TxID != 1 || p.Address != 7 || p.RTT <= 0 {
				t.Fatalf("late frame must refer to first request: %+v", p)
			}
			return
		}
	}
	t.Fatal("missing late response")
}
