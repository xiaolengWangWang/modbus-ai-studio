package diag

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"
)

// TimelineTrack identifies whether an event comes from the application-layer
// Modbus / .mbraw track or the network-layer PCAPNG / TCP capture track.
type TimelineTrack string

const (
	TrackApp     TimelineTrack = "APP"
	TrackNetwork TimelineTrack = "NETWORK"
)

// TCPFlags holds standard 6-bit TCP control flags.
type TCPFlags uint8

const (
	TCPFlagFIN TCPFlags = 1 << iota
	TCPFlagSYN
	TCPFlagRST
	TCPFlagPSH
	TCPFlagACK
	TCPFlagURG
)

// Has reports whether all bits in mask are set.
func (f TCPFlags) Has(mask TCPFlags) bool {
	return f&mask == mask
}

// String renders active TCP flags in compact order (e.g. "SYN,ACK" or "RST,ACK").
func (f TCPFlags) String() string {
	var parts []string
	if f.Has(TCPFlagSYN) {
		parts = append(parts, "SYN")
	}
	if f.Has(TCPFlagPSH) {
		parts = append(parts, "PSH")
	}
	if f.Has(TCPFlagACK) {
		parts = append(parts, "ACK")
	}
	if f.Has(TCPFlagFIN) {
		parts = append(parts, "FIN")
	}
	if f.Has(TCPFlagRST) {
		parts = append(parts, "RST")
	}
	if f.Has(TCPFlagURG) {
		parts = append(parts, "URG")
	}
	if len(parts) == 0 {
		return "NONE"
	}
	return strings.Join(parts, ",")
}

// TCPMeta contains decoded L3/L4 header fields extracted from a PCAPNG frame.
type TCPMeta struct {
	SrcIP          string
	DstIP          string
	SrcPort        uint16
	DstPort        uint16
	Seq            uint32
	Ack            uint32
	Flags          TCPFlags
	PayloadLen     int
	LinkType       int
	Retransmission bool
}

// EndpointSummary formats "srcIP:srcPort -> dstIP:dstPort".
func (m TCPMeta) EndpointSummary() string {
	return fmt.Sprintf("%s:%d -> %s:%d", m.SrcIP, m.SrcPort, m.DstIP, m.DstPort)
}

// TimelineAppFrame represents one application-layer Modbus frame (from SQLite
// packets or an EVR1 .mbraw file).
type TimelineAppFrame struct {
	Timestamp    time.Time
	Direction    string
	ConnectionID string
	RequestID    uint64
	CaptureUID   string
	Slave        byte
	Function     uint8
	Address      uint16
	Count        uint16
	Status       string
	RTT          time.Duration
	ErrText      string
	Raw          []byte
}

// TimelineNetworkFrame represents one network-layer frame (from PCAPNG or
// SQLite capture_blocks with Layer == "NETWORK").
type TimelineNetworkFrame struct {
	Timestamp      time.Time
	Direction      string
	ConnectionID   string
	CaptureUID     string
	LinkType       int
	OriginalLength int
	Detail         string
	Raw            []byte
}

// TimelineEvent is a single chronologically aligned entry on the dual-track timeline.
type TimelineEvent struct {
	Track        TimelineTrack
	Timestamp    time.Time
	Direction    string
	ConnectionID string
	RequestID    uint64
	CaptureUID   string
	Status       string
	ErrText      string
	RawHex       string
	TCP          *TCPMeta
	Summary      string
}

// VerdictKind classifies the dominant root cause across app and network tracks.
type VerdictKind string

const (
	VerdictHealthy             VerdictKind = "HEALTHY"
	VerdictNetworkRST          VerdictKind = "NETWORK_RST"
	VerdictNetworkRetransmit   VerdictKind = "NETWORK_RETRANSMIT"
	VerdictNetworkFIN          VerdictKind = "NETWORK_FIN"
	VerdictProtocolException   VerdictKind = "PROTOCOL_EXCEPTION"
	VerdictSlaveTimeout        VerdictKind = "SLAVE_TIMEOUT"
	VerdictInsufficientNetwork VerdictKind = "INSUFFICIENT_NETWORK"
)

// TimelineInput collects both tracks for alignment and root-cause analysis.
type TimelineInput struct {
	SessionID     int64
	AppFrames     []TimelineAppFrame
	NetworkFrames []TimelineNetworkFrame
}

// DualTrackTimeline is the aligned application + network diagnostic timeline.
type DualTrackTimeline struct {
	SessionID         int64
	From              time.Time
	To                time.Time
	Events            []TimelineEvent
	AppCount          int
	NetworkCount      int
	TCPCount          int
	RetransmitCount   int
	RSTCount          int
	FINCount          int
	AppTimeoutCount   int
	AppExceptionCount int
	AppErrorCount     int
	Verdict           VerdictKind
	VerdictTitle      string
	VerdictDetail     string
	Evidence          []string
}

// DecodeTCPFrame parses an IPv4 or IPv6 TCP packet from a raw link-layer frame.
// Supports Ethernet (1, including 802.1Q VLAN), BSD/macOS Loopback (0, 108),
// Raw IP (101), Linux cooked SLL (113), and SLL2 (276).
func DecodeTCPFrame(linkType int, raw []byte) (TCPMeta, bool) {
	ipData, ipVer, ok := stripLinkHeader(linkType, raw)
	if !ok || len(ipData) == 0 {
		return TCPMeta{}, false
	}

	var (
		srcIP, dstIP string
		tcpData      []byte
	)
	switch ipVer {
	case 4:
		if len(ipData) < 20 {
			return TCPMeta{}, false
		}
		ihl := int(ipData[0]&0x0F) * 4
		if ihl < 20 || len(ipData) < ihl {
			return TCPMeta{}, false
		}
		if ipData[9] != 6 { // IPPROTO_TCP
			return TCPMeta{}, false
		}
		if binary.BigEndian.Uint16(ipData[6:8])&0x1FFF != 0 { // skip non-first IPv4 fragments
			return TCPMeta{}, false
		}
		totalLen := int(binary.BigEndian.Uint16(ipData[2:4]))
		if totalLen >= ihl && totalLen <= len(ipData) {
			tcpData = ipData[ihl:totalLen]
		} else {
			tcpData = ipData[ihl:]
		}
		srcIP = netip.AddrFrom4([4]byte(ipData[12:16])).String()
		dstIP = netip.AddrFrom4([4]byte(ipData[16:20])).String()
	case 6:
		if len(ipData) < 40 || ipData[6] != 6 {
			return TCPMeta{}, false
		}
		payloadLen := int(binary.BigEndian.Uint16(ipData[4:6]))
		if 40+payloadLen <= len(ipData) {
			tcpData = ipData[40 : 40+payloadLen]
		} else {
			tcpData = ipData[40:]
		}
		srcIP = netip.AddrFrom16([16]byte(ipData[8:24])).String()
		dstIP = netip.AddrFrom16([16]byte(ipData[24:40])).String()
	default:
		return TCPMeta{}, false
	}

	if len(tcpData) < 20 {
		return TCPMeta{}, false
	}
	dataOff := int(tcpData[12]>>4) * 4
	if dataOff < 20 || dataOff > len(tcpData) {
		return TCPMeta{}, false
	}

	return TCPMeta{
		SrcIP:      srcIP,
		DstIP:      dstIP,
		SrcPort:    binary.BigEndian.Uint16(tcpData[0:2]),
		DstPort:    binary.BigEndian.Uint16(tcpData[2:4]),
		Seq:        binary.BigEndian.Uint32(tcpData[4:8]),
		Ack:        binary.BigEndian.Uint32(tcpData[8:12]),
		Flags:      TCPFlags(tcpData[13] & 0x3F),
		PayloadLen: len(tcpData) - dataOff,
		LinkType:   linkType,
	}, true
}

func stripLinkHeader(linkType int, raw []byte) ([]byte, int, bool) {
	switch linkType {
	case 1: // LINKTYPE_ETHERNET
		if len(raw) < 14 {
			return nil, 0, false
		}
		ethType := binary.BigEndian.Uint16(raw[12:14])
		off := 14
		for ethType == 0x8100 || ethType == 0x88A8 { // 802.1Q / QinQ VLAN
			if len(raw) < off+4 {
				return nil, 0, false
			}
			ethType = binary.BigEndian.Uint16(raw[off+2 : off+4])
			off += 4
		}
		switch ethType {
		case 0x0800:
			return raw[off:], 4, true
		case 0x86DD:
			return raw[off:], 6, true
		default:
			return nil, 0, false
		}
	case 0, 108: // DLT_NULL / DLT_LOOP
		if len(raw) < 5 {
			return nil, 0, false
		}
		ver := int(raw[4] >> 4)
		if ver == 4 || ver == 6 {
			return raw[4:], ver, true
		}
		return nil, 0, false
	case 101: // LINKTYPE_RAW
		if len(raw) < 1 {
			return nil, 0, false
		}
		ver := int(raw[0] >> 4)
		if ver == 4 || ver == 6 {
			return raw, ver, true
		}
		return nil, 0, false
	case 113: // LINKTYPE_LINUX_SLL
		if len(raw) < 16 {
			return nil, 0, false
		}
		proto := binary.BigEndian.Uint16(raw[14:16])
		switch proto {
		case 0x0800:
			return raw[16:], 4, true
		case 0x86DD:
			return raw[16:], 6, true
		default:
			return nil, 0, false
		}
	case 276: // LINKTYPE_LINUX_SLL2
		if len(raw) < 20 {
			return nil, 0, false
		}
		proto := binary.BigEndian.Uint16(raw[0:2])
		switch proto {
		case 0x0800:
			return raw[20:], 4, true
		case 0x86DD:
			return raw[20:], 6, true
		default:
			return nil, 0, false
		}
	default:
		// Best-effort fallback when linkType is unset (0 handled above) and payload starts with IPv4/IPv6.
		if len(raw) >= 20 {
			ver := int(raw[0] >> 4)
			if ver == 4 || ver == 6 {
				return raw, ver, true
			}
		}
		return nil, 0, false
	}
}

type tcpSegKey struct {
	srcIP      string
	dstIP      string
	srcPort    uint16
	dstPort    uint16
	seq        uint32
	payloadLen int
	isSYN      bool
	isFIN      bool
}

// BuildDualTrackTimeline aligns application-layer Modbus / .mbraw frames with
// network-layer PCAPNG captures and produces a deterministic root-cause verdict.
func BuildDualTrackTimeline(in TimelineInput) DualTrackTimeline {
	out := DualTrackTimeline{
		SessionID:    in.SessionID,
		AppCount:     len(in.AppFrames),
		NetworkCount: len(in.NetworkFrames),
		Events:       make([]TimelineEvent, 0, len(in.AppFrames)+len(in.NetworkFrames)),
	}

	for _, af := range in.AppFrames {
		ev := TimelineEvent{
			Track:        TrackApp,
			Timestamp:    af.Timestamp,
			Direction:    strings.TrimSpace(af.Direction),
			ConnectionID: af.ConnectionID,
			RequestID:    af.RequestID,
			CaptureUID:   af.CaptureUID,
			Status:       strings.TrimSpace(af.Status),
			ErrText:      strings.TrimSpace(af.ErrText),
			RawHex:       formatRawBytesHex(af.Raw),
		}
		ev.Summary = formatAppSummary(af)
		if isTimeoutAppFrame(af) {
			out.AppTimeoutCount++
			out.AppErrorCount++
		} else if isExceptionAppFrame(af) {
			out.AppExceptionCount++
			out.AppErrorCount++
		} else if isFaultAppFrame(af) {
			out.AppErrorCount++
		}
		out.Events = append(out.Events, ev)
	}

	// Sort network frames first by timestamp so retransmission detection is chronological.
	netFrames := make([]TimelineNetworkFrame, len(in.NetworkFrames))
	copy(netFrames, in.NetworkFrames)
	sort.SliceStable(netFrames, func(i, j int) bool {
		return netFrames[i].Timestamp.Before(netFrames[j].Timestamp)
	})

	seenSegs := make(map[tcpSegKey]int, len(netFrames))
	for _, nf := range netFrames {
		ev := TimelineEvent{
			Track:        TrackNetwork,
			Timestamp:    nf.Timestamp,
			Direction:    strings.TrimSpace(nf.Direction),
			ConnectionID: nf.ConnectionID,
			CaptureUID:   nf.CaptureUID,
			RawHex:       formatRawBytesHex(nf.Raw),
		}
		if tcp, ok := DecodeTCPFrame(nf.LinkType, nf.Raw); ok {
			out.TCPCount++
			if tcp.Flags.Has(TCPFlagRST) {
				out.RSTCount++
			}
			if tcp.Flags.Has(TCPFlagFIN) {
				out.FINCount++
			}
			if tcp.PayloadLen > 0 || tcp.Flags.Has(TCPFlagSYN) || tcp.Flags.Has(TCPFlagFIN) {
				key := tcpSegKey{
					srcIP:      tcp.SrcIP,
					dstIP:      tcp.DstIP,
					srcPort:    tcp.SrcPort,
					dstPort:    tcp.DstPort,
					seq:        tcp.Seq,
					payloadLen: tcp.PayloadLen,
					isSYN:      tcp.Flags.Has(TCPFlagSYN),
					isFIN:      tcp.Flags.Has(TCPFlagFIN),
				}
				seenSegs[key]++
				if seenSegs[key] > 1 {
					tcp.Retransmission = true
					out.RetransmitCount++
				}
			}
			tcpCopy := tcp
			ev.TCP = &tcpCopy
			ev.Summary = formatTCPSummary(tcp)
		} else {
			ev.Summary = strings.TrimSpace(nf.Detail)
			if ev.Summary == "" {
				ev.Summary = fmt.Sprintf("网络帧（link=%d，%d B）", nf.LinkType, len(nf.Raw))
			}
		}
		out.Events = append(out.Events, ev)
	}

	sort.SliceStable(out.Events, func(i, j int) bool {
		ti, tj := out.Events[i].Timestamp, out.Events[j].Timestamp
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if out.Events[i].Track != out.Events[j].Track {
			return out.Events[i].Track == TrackApp
		}
		return false
	})

	for _, ev := range out.Events {
		if ev.Timestamp.IsZero() {
			continue
		}
		if out.From.IsZero() || ev.Timestamp.Before(out.From) {
			out.From = ev.Timestamp
		}
		if out.To.IsZero() || ev.Timestamp.After(out.To) {
			out.To = ev.Timestamp
		}
	}

	classifyDualTrack(&out)
	return out
}

func classifyDualTrack(tl *DualTrackTimeline) {
	switch {
	case tl.RSTCount > 0 && (tl.AppErrorCount > 0 || tl.AppCount == 0):
		tl.Verdict = VerdictNetworkRST
		tl.VerdictTitle = "网络层 TCP RST 断连"
		tl.VerdictDetail = fmt.Sprintf("时间窗内检测到 %d 次 TCP RST 复位帧（伴随 %d 次应用层异常），根因为对端/网关/防火墙主动复位连接，非单纯从站响应慢。", tl.RSTCount, tl.AppErrorCount)
		tl.Evidence = append(tl.Evidence, fmt.Sprintf("TCP RST 计数: %d", tl.RSTCount))
	case tl.RetransmitCount > 0 && (tl.AppErrorCount > 0 || tl.AppCount == 0):
		tl.Verdict = VerdictNetworkRetransmit
		tl.VerdictTitle = "网络层 TCP 重传/丢包"
		tl.VerdictDetail = fmt.Sprintf("时间窗内检测到 %d 次 TCP 重传（伴随 %d 次应用层超时/异常），说明报文在网络链路发生丢包或拥塞，应优先排查交换机/网线/无线链路。", tl.RetransmitCount, tl.AppErrorCount)
		tl.Evidence = append(tl.Evidence, fmt.Sprintf("TCP 重传计数: %d", tl.RetransmitCount))
	case tl.FINCount > 0 && tl.AppErrorCount > 0:
		tl.Verdict = VerdictNetworkFIN
		tl.VerdictTitle = "网络层 TCP FIN 连接关闭"
		tl.VerdictDetail = fmt.Sprintf("时间窗内检测到 %d 次 TCP FIN 关闭帧并伴随 %d 次应用层错误，对端或网关在事务完成前正常关闭了 TCP 会话。", tl.FINCount, tl.AppErrorCount)
		tl.Evidence = append(tl.Evidence, fmt.Sprintf("TCP FIN 计数: %d", tl.FINCount))
	case tl.AppExceptionCount > 0:
		tl.Verdict = VerdictProtocolException
		tl.VerdictTitle = "从站协议异常（Modbus Exception）"
		tl.VerdictDetail = fmt.Sprintf("网络层未见重传或断连，从站明确返回了 %d 次 Modbus 异常码，请核对功能码、寄存器地址范围与数据类型宽度。", tl.AppExceptionCount)
		tl.Evidence = append(tl.Evidence, fmt.Sprintf("Modbus 协议异常计数: %d", tl.AppExceptionCount))
	case tl.AppTimeoutCount > 0 && tl.TCPCount > 0:
		tl.Verdict = VerdictSlaveTimeout
		tl.VerdictTitle = "从站应用层超时（TCP 传输正常）"
		tl.VerdictDetail = fmt.Sprintf("TCP 层共捕获 %d 帧且无重传/RST/FIN，但应用层发生 %d 次超时，说明请求已送达 TCP 对端但从站或串口下游未应答。", tl.TCPCount, tl.AppTimeoutCount)
		tl.Evidence = append(tl.Evidence, fmt.Sprintf("应用层超时: %d，TCP 正常帧: %d", tl.AppTimeoutCount, tl.TCPCount))
	case tl.AppErrorCount > 0 && tl.NetworkCount == 0:
		tl.Verdict = VerdictInsufficientNetwork
		tl.VerdictTitle = "仅应用层数据（缺少 PCAPNG 网络抓包）"
		tl.VerdictDetail = fmt.Sprintf("检测到 %d 次应用层异常，但当前会话未采集到网络层 PCAPNG 帧，无法区分网络丢包与从站超时。", tl.AppErrorCount)
		tl.Evidence = append(tl.Evidence, "网络层帧数: 0")
	case tl.AppErrorCount > 0:
		tl.Verdict = VerdictInsufficientNetwork
		tl.VerdictTitle = "应用层异常原因待进一步核对"
		tl.VerdictDetail = fmt.Sprintf("检测到 %d 次应用层异常，但当前网络层未见对应的 TCP 重传、RST/FIN、协议异常或纯超时特征，请核对 CRC/连接状态及抓包范围。", tl.AppErrorCount)
		tl.Evidence = append(tl.Evidence, fmt.Sprintf("应用层异常: %d，网络层帧数: %d", tl.AppErrorCount, tl.NetworkCount))
	default:
		tl.Verdict = VerdictHealthy
		tl.VerdictTitle = "双轨通信正常"
		tl.VerdictDetail = fmt.Sprintf("共对齐应用层 %d 帧与网络层 %d 帧（TCP %d 帧），未发现网络重传、RST 断连或应用层异常。", tl.AppCount, tl.NetworkCount, tl.TCPCount)
	}
}

// FormatReport renders a concise human-readable & AI-ready dual-track timeline summary.
func (tl DualTrackTimeline) FormatReport() string {
	var sb strings.Builder
	sb.WriteString("[.mbraw + PCAPNG 双轨时间线诊断]\n")
	sb.WriteString(fmt.Sprintf("结论: [%s] %s\n", tl.Verdict, tl.VerdictTitle))
	sb.WriteString(fmt.Sprintf("说明: %s\n", tl.VerdictDetail))
	sb.WriteString(fmt.Sprintf("统计: 应用层 %d 帧（超时 %d / 异常 %d / 总错 %d）| 网络层 %d 帧（TCP %d / 重传 %d / RST %d / FIN %d）\n",
		tl.AppCount, tl.AppTimeoutCount, tl.AppExceptionCount, tl.AppErrorCount,
		tl.NetworkCount, tl.TCPCount, tl.RetransmitCount, tl.RSTCount, tl.FINCount,
	))
	if len(tl.Events) > 0 {
		sb.WriteString("\n[对齐事件序列]\n")
		for _, ev := range tl.Events {
			ts := "-"
			if !ev.Timestamp.IsZero() {
				ts = ev.Timestamp.Format("15:04:05.000000")
			}
			line := fmt.Sprintf("- %s [%s/%s] %s", ts, ev.Track, emptyOr(ev.Direction, "-"), ev.Summary)
			if ev.ErrText != "" {
				line += " | ERR: " + ev.ErrText
			}
			sb.WriteString(line + "\n")
		}
	}
	return sb.String()
}

func formatAppSummary(af TimelineAppFrame) string {
	if af.Slave == 0 && af.Function == 0 {
		if af.CaptureUID != "" {
			return fmt.Sprintf("EVR 原始帧 (%d B) uid=%s", len(af.Raw), af.CaptureUID)
		}
		return fmt.Sprintf("应用层帧 (%d B)", len(af.Raw))
	}
	s := fmt.Sprintf("站号 %d · FC%02d · 地址 %d × %d", af.Slave, af.Function, af.Address, af.Count)
	if af.Status != "" {
		s += " · " + af.Status
	}
	if af.RTT > 0 {
		s += fmt.Sprintf(" · %dms", af.RTT.Milliseconds())
	}
	return s
}

func formatTCPSummary(m TCPMeta) string {
	s := fmt.Sprintf("TCP %s [%s] seq=%d len=%d", m.EndpointSummary(), m.Flags.String(), m.Seq, m.PayloadLen)
	if m.Retransmission {
		s += " [RETRANSMIT]"
	}
	return s
}

func formatRawBytesHex(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	const maxBytes = 32
	truncated := false
	if len(raw) > maxBytes {
		raw = raw[:maxBytes]
		truncated = true
	}
	parts := make([]string, len(raw))
	for i, b := range raw {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	if truncated {
		return strings.Join(parts, " ") + " ..."
	}
	return strings.Join(parts, " ")
}

func isTimeoutAppFrame(af TimelineAppFrame) bool {
	st := strings.ToUpper(strings.TrimSpace(af.Status))
	errLower := strings.ToLower(af.ErrText)
	return strings.Contains(st, "TIMEOUT") || strings.Contains(errLower, "timeout") || strings.Contains(errLower, "超时")
}

func isExceptionAppFrame(af TimelineAppFrame) bool {
	st := strings.ToUpper(strings.TrimSpace(af.Status))
	errLower := strings.ToLower(af.ErrText)
	if strings.Contains(st, "EXCEPTION") || strings.Contains(errLower, "exception") || strings.Contains(errLower, "异常") {
		return true
	}
	return af.Function&0x80 != 0
}

func isFaultAppFrame(af TimelineAppFrame) bool {
	if strings.TrimSpace(af.ErrText) != "" {
		return true
	}
	st := strings.ToUpper(strings.TrimSpace(af.Status))
	switch st {
	case "", "OK", "SUCCESS", "SENT":
		return false
	default:
		return true
	}
}
