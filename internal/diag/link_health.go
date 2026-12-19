package diag

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

type LinkOutcome uint8

const (
	LinkOK LinkOutcome = iota + 1
	LinkTimeout
	LinkChecksum
	LinkException
	LinkDisconnected
	LinkNonstandard
	LinkLate
	LinkUnexpected
)

const linkWindow = 256

type linkKey struct{ slave, fc byte }
type linkBucket struct {
	profile LinkProfile
	samples []time.Duration
	next    int
}

// LinkProfiler belongs to one logical session. The zero value is ready for use.
// Counters are cumulative. Only successful RTTs use a sliding window.
type LinkProfiler struct {
	mu               sync.Mutex
	buckets          map[linkKey]*linkBucket
	late, unexpected uint64
}

type LinkProfile struct {
	Slave, FC                                                                              byte
	Attempts, Success, Timeouts, ChecksumErrors, Exceptions, ConnectionErrors, Nonstandard uint64
	ExceptionCodes                                                                         map[byte]uint64
	SuccessRate, TimeoutRate, ChecksumRate                                                 float64 // fractions in [0,1]
	Samples                                                                                int
	Min, P50, P95, P99, Max, Jitter                                                        time.Duration
}

type LinkHealthReport struct {
	Profiles         []LinkProfile
	Late, Unexpected uint64
	Grade            string
	Findings         []string
}

// Observe accepts terminal attempts and independent frame diagnostics.
// Late and mismatched frames may have no reliable request owner.
func (p *LinkProfiler) Observe(slave, fc byte, outcome LinkOutcome, rtt time.Duration, code byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch outcome {
	case LinkLate:
		p.late++
		return
	case LinkUnexpected:
		p.unexpected++
		return
	}
	if outcome < LinkOK || outcome > LinkNonstandard {
		return
	}
	if p.buckets == nil {
		p.buckets = make(map[linkKey]*linkBucket)
	}
	key := linkKey{slave, fc}
	b := p.buckets[key]
	if b == nil {
		b = &linkBucket{profile: LinkProfile{Slave: slave, FC: fc}}
		p.buckets[key] = b
	}
	s := &b.profile
	s.Attempts++
	switch outcome {
	case LinkOK:
		s.Success++
		if rtt > 0 {
			if len(b.samples) < linkWindow {
				b.samples = append(b.samples, rtt)
			} else {
				b.samples[b.next] = rtt
				b.next = (b.next + 1) % linkWindow
			}
		}
	case LinkTimeout:
		s.Timeouts++
	case LinkChecksum:
		s.ChecksumErrors++
	case LinkException:
		s.Exceptions++
		if code != 0 {
			if s.ExceptionCodes == nil {
				s.ExceptionCodes = make(map[byte]uint64)
			}
			s.ExceptionCodes[code]++
		}
	case LinkDisconnected:
		s.ConnectionErrors++
	case LinkNonstandard:
		s.Nonstandard++
	}
}

func (p *LinkProfiler) Snapshot() LinkHealthReport {
	p.mu.Lock()
	r := LinkHealthReport{Late: p.late, Unexpected: p.unexpected}
	copies := make([]linkBucket, 0, len(p.buckets))
	for _, b := range p.buckets {
		c := *b
		c.profile.ExceptionCodes = maps.Clone(c.profile.ExceptionCodes)
		c.samples = slices.Clone(c.samples)
		copies = append(copies, c)
	}
	p.mu.Unlock()
	// Sort outside the observer lock. Use nearest-rank percentiles.
	slices.SortFunc(copies, func(a, b linkBucket) int {
		return (int(a.profile.Slave)-int(b.profile.Slave))*256 + int(a.profile.FC) - int(b.profile.FC)
	})
	for _, b := range copies {
		s := b.profile
		n := float64(s.Attempts)
		s.SuccessRate = float64(s.Success) / n
		s.TimeoutRate = float64(s.Timeouts) / n
		s.ChecksumRate = float64(s.ChecksumErrors) / n
		s.Samples = len(b.samples)
		if s.Samples > 0 {
			slices.Sort(b.samples)
			rank := func(q int) time.Duration { return b.samples[(q*s.Samples-1)/100] }
			s.Min, s.P50, s.P95, s.P99, s.Max = b.samples[0], rank(50), rank(95), rank(99), rank(100)
			s.Jitter = s.P95 - s.P50
		}
		r.Profiles = append(r.Profiles, s)
	}
	r.assess()
	return r
}

func (r *LinkHealthReport) assess() {
	type station struct{ attempts, timeouts uint64 }
	var stations [256]station
	var attempts, errors, disconnects uint64
	var checksum, jitter, exception, nonstandard bool
	for _, s := range r.Profiles {
		st := &stations[s.Slave]
		st.attempts += s.Attempts
		st.timeouts += s.Timeouts
		attempts += s.Attempts
		errors += s.Attempts - s.Success
		disconnects += s.ConnectionErrors
		nonstandard = nonstandard || s.Nonstandard >= 3 && float64(s.Nonstandard)/float64(s.Attempts) >= 0.1
		checksum = checksum || s.ChecksumErrors >= 3 && s.ChecksumRate >= 0.05
		jitter = jitter || s.Samples >= 20 && s.Jitter >= 50*time.Millisecond && s.Jitter >= s.P50
		for _, count := range s.ExceptionCodes {
			if count >= 3 && float64(count)/float64(s.Attempts) >= 0.1 {
				exception = true
			}
		}
	}
	add := func(msg string) { r.Findings = append(r.Findings, msg) }
	if checksum {
		add("CRC/LRC 校验错误频繁。使用 RS-485 时请检查屏蔽、接地、终端电阻和串口参数。")
	}
	// Compare stations, not function codes. Require five attempts per station.
	eligible, bad, only := 0, 0, 0
	for id, s := range stations {
		if s.attempts < 5 {
			continue
		}
		eligible++
		if s.timeouts >= 3 && s.timeouts*5 >= s.attempts {
			bad++
			only = id
		}
	}
	switch {
	case bad >= 2 && bad == eligible:
		add("所有样本充足的站号均频繁超时。请检查总线、网关和公共超时设置。")
	case bad == 1 && eligible > 1:
		add(fmt.Sprintf("仅站号 %d 频繁超时。请检查该站供电、地址和响应时间。", only))
	case bad > 0:
		add("部分站号频繁超时或缺少对照站。请核对站号、接线和超时设置。")
	}
	if jitter {
		add("响应抖动较高。请对照轮询周期检查链路负载和设备处理时间。")
	}
	if r.Late+r.Unexpected >= 3 {
		add("晚到或不匹配帧频繁。请核对响应超时和事务号，并排查多主站冲突。")
	}
	if exception {
		add("同一协议异常码频繁出现。请按异常码核对功能码、地址范围和设备状态。")
	}
	if nonstandard {
		add("非标准响应频繁。请核对协议模式、响应功能码和网关转发设置。")
	}
	if disconnects >= 3 {
		add("连接不稳定。请检查连接日志、网络或串口状态。")
	}
	switch {
	case len(r.Findings) > 0:
		r.Grade = "需排查"
	case attempts < 5:
		r.Grade = "样本不足"
	case errors+r.Late+r.Unexpected > 0:
		r.Grade = "需关注"
	default:
		r.Grade = "良好"
	}
}

// Format renders only numeric observations and fixed guidance. With a target,
// restrict the detail to that station while retaining session-wide findings.
func (r LinkHealthReport) Format(target *byte) string {
	var out strings.Builder
	fmt.Fprintf(&out, "当前主连接会话体检：%s（晚到 %d，不匹配 %d）", r.Grade, r.Late, r.Unexpected)
	for _, f := range r.Findings {
		fmt.Fprintf(&out, "\n• %s", f)
	}
	shown := 0
	for _, s := range r.Profiles {
		if target != nil && s.Slave != *target {
			continue
		}
		if target != nil && shown == 8 {
			out.WriteString("\n仅列出目标站前 8 个功能码。")
			break
		}
		shown++
		fmt.Fprintf(&out, "\n站号 %d FC %02X · %d 次 · 成功 %.1f%% · 超时 %.1f%% · CRC/LRC %.1f%% · 连接错误 %d · 非标准 %d · 异常 %d", s.Slave, s.FC, s.Attempts, 100*s.SuccessRate, 100*s.TimeoutRate, 100*s.ChecksumRate, s.ConnectionErrors, s.Nonstandard, s.Exceptions)
		for i, code := range slices.Sorted(maps.Keys(s.ExceptionCodes)) {
			if target != nil && i == 8 {
				out.WriteString(" …")
				break
			}
			fmt.Fprintf(&out, " 0x%02X×%d", code, s.ExceptionCodes[code])
		}
		if s.Samples > 0 {
			fmt.Fprintf(&out, "\nRTT 最近 %d 次 · 最小 %s · P50 %s · P95 %s · P99 %s · 最大 %s · 抖动 %s", s.Samples, s.Min, s.P50, s.P95, s.P99, s.Max, s.Jitter)
		}
	}
	if target != nil && shown == 0 {
		out.WriteString("\n目标站暂无请求样本。")
	}
	return out.String()
}
