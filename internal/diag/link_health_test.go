package diag

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLinkWindowAndRates(t *testing.T) {
	var p LinkProfiler
	if r := p.Snapshot(); r.Grade != "样本不足" || len(r.Profiles) != 0 {
		t.Fatal(r)
	}
	p.Observe(9, 4, LinkOK, time.Hour, 0)
	for i := 1; i <= linkWindow; i++ {
		p.Observe(9, 4, LinkOK, time.Duration(i)*time.Millisecond, 0)
	}
	p.Observe(1, 4, LinkTimeout, time.Hour, 0)
	p.Observe(1, 3, LinkOK, 0, 0)
	p.Observe(1, 3, LinkChecksum, time.Hour, 0)
	p.Observe(1, 3, LinkTimeout, time.Hour, 0)
	p.Observe(1, 3, LinkException, time.Hour, 2)
	p.Observe(1, 3, LinkLate, time.Hour, 0)
	p.Observe(1, 3, LinkUnexpected, time.Hour, 0)
	r := p.Snapshot()
	if len(r.Profiles) != 3 || r.Late != 1 || r.Unexpected != 1 {
		t.Fatal(r)
	}
	a, b := r.Profiles[0], r.Profiles[2]
	if a.Slave != 1 || a.FC != 3 || a.Attempts != 4 || a.Samples != 0 || a.SuccessRate != .25 || a.ChecksumRate != .25 || a.TimeoutRate != .25 || a.ExceptionCodes[2] != 1 {
		t.Fatal(a)
	}
	if b.Samples != 256 || b.Attempts != 257 || b.Min != time.Millisecond || b.P50 != 128*time.Millisecond || b.P95 != 244*time.Millisecond || b.P99 != 254*time.Millisecond || b.Max != 256*time.Millisecond || b.Jitter != 116*time.Millisecond {
		t.Fatal(b)
	}
}

func TestLinkRules(t *testing.T) {
	var p LinkProfiler
	for range 5 {
		p.Observe(1, 3, LinkTimeout, 0, 0)
		p.Observe(2, 3, LinkOK, time.Millisecond, 0)
	}
	if !strings.Contains(p.Snapshot().Format(nil), "仅站号 1") {
		t.Fatal(p.Snapshot())
	}
	for range 3 {
		p.Observe(2, 4, LinkTimeout, 0, 0)
		p.Observe(3, 4, LinkChecksum, 0, 0)
		p.Observe(4, 3, LinkException, 0, 2)
		p.Observe(5, 3, LinkDisconnected, 0, 0)
		p.Observe(0, 0, LinkLate, 0, 0)
	}
	for i := range 20 {
		p.Observe(2, 5, LinkOK, time.Duration(1+i%2*100)*time.Millisecond, 0)
	}
	// Station 2 has 3 timeouts out of 28, below the station threshold.
	if !strings.Contains(p.Snapshot().Format(nil), "仅站号 1") {
		t.Fatal(p.Snapshot())
	}
	for range 4 {
		p.Observe(2, 4, LinkTimeout, 0, 0)
	}
	r := p.Snapshot()
	if len(r.Findings) != 6 || r.Grade != "需排查" {
		t.Fatal(r)
	}
	for _, s := range []string{"RS-485", "所有样本充足", "抖动较高", "多主站", "协议异常码", "连接不稳定"} {
		if !strings.Contains(r.Format(nil), s) {
			t.Fatal(s, r)
		}
	}
}

func TestLinkHealthBundleIsolation(t *testing.T) {
	var p LinkProfiler
	p.Observe(1, 3, LinkException, 0, 2)
	p.Observe(2, 4, LinkOK, time.Second, 0)
	r := p.Snapshot()
	b := BuildDiagnosticBundle(BundleBuildInput{Point: SnapshotItem{Key: PointKey{SlaveID: 1}}, LinkHealth: &r})
	r.Profiles[0].ExceptionCodes[2] = 42
	text := b.FormatPromptContext()
	if !strings.Contains(text, "0x02×1") || strings.Contains(text, "站号 2 FC") || p.Snapshot().Profiles[0].ExceptionCodes[2] != 1 {
		t.Fatal(text)
	}
	if strings.Contains((DiagnosticBundle{}).FormatPromptContext(), "链路质量") {
		t.Fatal("unexpected empty section")
	}
}

func TestLinkConcurrentSnapshots(t *testing.T) {
	var p LinkProfiler
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				p.Observe(1, 3, LinkOK, time.Millisecond, 0)
			}
		})
	}
	for range 100 {
		p.Snapshot()
	}
	wg.Wait()
	r := p.Snapshot()
	if r.Profiles[0].Attempts != 2000 || r.Grade != "良好" {
		t.Fatal(r)
	}
}

func TestLinkNonstandardThreshold(t *testing.T) {
	for _, tc := range []struct {
		bad, good int
		grade     string
	}{{3, 0, "需排查"}, {3, 27, "需排查"}, {3, 28, "需关注"}, {2, 8, "需关注"}} {
		var p LinkProfiler
		for range tc.bad {
			p.Observe(1, 3, LinkNonstandard, 0, 0)
		}
		for range tc.good {
			p.Observe(1, 3, LinkOK, time.Millisecond, 0)
		}
		r := p.Snapshot()
		if r.Grade != tc.grade || tc.grade == "需排查" && !strings.Contains(strings.Join(r.Findings, ""), "非标准") {
			t.Errorf("%+v: %+v", tc, r)
		}
	}
}
