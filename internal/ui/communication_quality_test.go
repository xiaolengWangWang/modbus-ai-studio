package ui

import (
	"strings"
	"sync"
	"testing"
	"time"

	"modbus-ai-studio/internal/simulator"

	"modbus-ai-studio/internal/modbus"
)

func TestCommunicationQualityCountsTerminalAttempts(t *testing.T) {
	var q communicationQuality
	for _, status := range []modbus.Status{
		modbus.StatusSuccess, modbus.StatusSuccess, modbus.StatusTimeout,
		modbus.StatusCRCError, modbus.StatusException, modbus.StatusConnectionError,
		modbus.StatusNonstandard, modbus.StatusCancelled, modbus.StatusLate,
		modbus.StatusUnexpected, modbus.StatusParseError,
	} {
		q.observe(modbus.Packet{Dir: modbus.DirRX, Status: status, RequestID: 1, RTT: 10*time.Millisecond})
	}
	q.observe(modbus.Packet{Dir: modbus.DirTX, Status: modbus.StatusSent, Slave: 0, Mode: modbus.ModeRTU})
	q.observe(modbus.Packet{Dir: modbus.DirTX, Status: modbus.StatusSent, Slave: 0, Mode: modbus.ModeTCP})
	q.observe(modbus.Packet{Dir: modbus.DirTX, Status: modbus.StatusConnectionError, RequestID: 2})
	q.observe(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusSuccess}) // no request identity
	got := q.snapshot()
	if got.success != 2 || got.failed() != 6 || got.completed() != 8 || got.cancelled != 1 || got.broadcasts != 1 ||
		got.late != 1 || got.unexpected != 1 || got.malformed != 1 || got.samples != 2 {
		t.Fatalf("unexpected counters: %+v", got)
	}
	if !strings.Contains(got.report(), "25.00%") || !strings.Contains(got.report(), "75.00%") {
		t.Fatal(got.report())
	}
}

func TestCommunicationQualityBoundedRTT(t *testing.T) {
	var q communicationQuality
	for i := 1; i <= qualityRTTCapacity+10; i++ {
		q.observe(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusSuccess, RequestID: uint64(i), RTT: time.Duration(i)*time.Millisecond})
	}
	s := q.snapshot()
	if s.success != qualityRTTCapacity+10 || s.samples != qualityRTTCapacity ||
		s.minRTT != 11*time.Millisecond || s.maxRTT != 1034*time.Millisecond ||
		s.meanRTT != 522500*time.Microsecond || s.p95RTT != 983*time.Millisecond {
		t.Fatalf("unexpected rolling window: %+v", s)
	}
}

func TestCommunicationQualityConcurrentAndSessionIsolation(t *testing.T) {
	var first, second session
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				first.quality.observe(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusSuccess, RequestID: uint64(i+1), RTT: time.Millisecond})
				_ = first.quality.snapshot()
			}
		}()
	}
	wg.Wait()
	if first.quality.snapshot().success != 400 || second.quality.snapshot().completed() != 0 {
		t.Fatal("lost samples or leaked into another session")
	}
	if !strings.Contains(second.quality.snapshot().report(), "暂无有效样本") {
		t.Fatal("empty session must not report fabricated timing")
	}
}

func TestCommunicationQualityUsesMainSessionTraffic(t *testing.T) {
	ws := independentProbeWorkspace(t, simulator.Faults{Slow: []simulator.SlowRange{{AddrRange: simulator.AddrRange{Start:0, Count:1}, Delay:20*time.Millisecond}}})
	var w *readWindow
	locked(func() {
		ws.proto.SetSelected(protoTCP)
		ws.timeoutE.SetText("1000")
		d := defaultDef()
		d.Start, d.Qty, d.Scan = 0, 1, 100*time.Millisecond
		w = ws.addWindow(d)
		ws.connect()
	})
	waitFor(t, 5*time.Second, "主连接通信质量样本", func() bool {
		return ws.session != nil && hasData(w) && ws.session.quality.snapshot().samples > 0
	})
	locked(func() {
		s := ws.session
		ws.showCommunicationQuality()
		report := overlayText(ws)
		if !strings.Contains(report, "100.00%") || !strings.Contains(report, "P95") {
			t.Fatalf("missing communication quality report: %s", report)
		}
		if ws.session != s {
			t.Fatal("opening statistics must not reconnect")
		}
		clearOverlays(ws)
	})
}

func TestCommunicationQualityLinkHealthBundle(t *testing.T) {
	ws := &Workspace{}
	if ws.sessionLinkHealth() != nil {
		t.Fatal("offline session has a profile")
	}
	ws.session = &session{}
	q := &ws.session.quality
	q.observe(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusCancelled, RequestID: 1})
	q.observe(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusTimeout})
	q.observe(modbus.Packet{Dir: modbus.DirTX, Status: modbus.StatusSent, Mode: modbus.ModeRTU})
	if ws.sessionLinkHealth() != nil {
		t.Fatal("cancelled, unowned and broadcast packets should not create profiles")
	}
	q.observe(modbus.Packet{Dir: modbus.DirRX, Slave: 7, Function: 3, RequestID: 2,
		Status: modbus.StatusException, Err: &modbus.ExceptionError{Function: 3, Code: 2}})
	q.observe(modbus.Packet{Dir: modbus.DirTX, Slave: 7, Function: 3, RequestID: 3,
		Status: modbus.StatusConnectionError})
	q.observe(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusLate})
	r := ws.sessionLinkHealth()
	if r == nil || len(r.Profiles) != 1 || r.Late != 1 {
		t.Fatalf("unexpected session profile %+v", r)
	}
	s := r.Profiles[0]
	if s.Slave != 7 || s.FC != 3 || s.Attempts != 2 || s.ConnectionErrors != 1 || s.ExceptionCodes[2] != 1 {
		t.Fatal(s)
	}
	ws.session = &session{}
	if ws.sessionLinkHealth() != nil {
		t.Fatal("profile survived a new session")
	}
}
