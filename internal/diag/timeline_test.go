package diag

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func buildEthIPv4TCP(srcIP, dstIP [4]byte, srcPort, dstPort uint16, seq, ack uint32, flags TCPFlags, payload []byte) []byte {
	eth := make([]byte, 14)
	binary.BigEndian.PutUint16(eth[12:14], 0x0800)

	ipLen := 20 + 20 + len(payload)
	ip := make([]byte, 20)
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
	ip[8] = 64
	ip[9] = 6 // TCP
	copy(ip[12:16], srcIP[:])
	copy(ip[16:20], dstIP[:])

	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp[0:2], srcPort)
	binary.BigEndian.PutUint16(tcp[2:4], dstPort)
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	binary.BigEndian.PutUint32(tcp[8:12], ack)
	tcp[12] = 5 << 4
	tcp[13] = byte(flags)

	out := make([]byte, 0, 14+ipLen)
	out = append(out, eth...)
	out = append(out, ip...)
	out = append(out, tcp...)
	out = append(out, payload...)
	return out
}

func TestDecodeTCPFrameLinkTypes(t *testing.T) {
	payload := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x00, 0x00, 0x00, 0x0A}
	ethFrame := buildEthIPv4TCP([4]byte{192, 168, 1, 10}, [4]byte{192, 168, 1, 20}, 51234, 502, 1000, 2000, TCPFlagPSH|TCPFlagACK, payload)

	meta, ok := DecodeTCPFrame(1, ethFrame)
	if !ok {
		t.Fatal("expected Ethernet IPv4 TCP frame to decode")
	}
	if meta.SrcIP != "192.168.1.10" || meta.DstIP != "192.168.1.20" || meta.SrcPort != 51234 || meta.DstPort != 502 || meta.PayloadLen != len(payload) || !meta.Flags.Has(TCPFlagPSH|TCPFlagACK) {
		t.Fatalf("unexpected decoded Ethernet TCP meta: %+v", meta)
	}

	// 802.1Q VLAN tagged Ethernet frame.
	vlanFrame := make([]byte, 0, len(ethFrame)+4)
	vlanFrame = append(vlanFrame, ethFrame[:12]...)
	vlanFrame = append(vlanFrame, 0x81, 0x00, 0x00, 0x0A)
	vlanFrame = append(vlanFrame, ethFrame[12:]...)
	if vm, ok := DecodeTCPFrame(1, vlanFrame); !ok || vm.DstPort != 502 || vm.PayloadLen != len(payload) {
		t.Fatalf("expected 802.1Q VLAN TCP frame to decode, ok=%v meta=%+v", ok, vm)
	}

	// Raw IP (linkType 101).
	if rm, ok := DecodeTCPFrame(101, ethFrame[14:]); !ok || rm.Seq != 1000 {
		t.Fatalf("expected Raw IP TCP frame to decode, ok=%v meta=%+v", ok, rm)
	}

	// BSD/macOS Loopback (linkType 0).
	loopFrame := append([]byte{0x02, 0x00, 0x00, 0x00}, ethFrame[14:]...)
	if lm, ok := DecodeTCPFrame(0, loopFrame); !ok || lm.SrcPort != 51234 {
		t.Fatalf("expected Loopback TCP frame to decode, ok=%v meta=%+v", ok, lm)
	}
}

func TestDualTrackTimelineDistinguishesRootCauses(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	mbReq := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x00, 0x00, 0x00, 0x0A}
	src := [4]byte{10, 0, 0, 10}
	dst := [4]byte{10, 0, 0, 20}

	// 1. Network RST during app timeout -> NETWORK_RST.
	rstTL := BuildDualTrackTimeline(TimelineInput{
		SessionID: 1,
		AppFrames: []TimelineAppFrame{
			{Timestamp: t0, Direction: "TX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "SENT", Raw: mbReq},
			{Timestamp: t0.Add(200 * time.Millisecond), Direction: "RX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "TIMEOUT", ErrText: "read tcp: connection reset by peer"},
		},
		NetworkFrames: []TimelineNetworkFrame{
			{Timestamp: t0.Add(1 * time.Millisecond), Direction: "TX", LinkType: 1, Raw: buildEthIPv4TCP(src, dst, 50000, 502, 100, 1, TCPFlagPSH|TCPFlagACK, mbReq)},
			{Timestamp: t0.Add(50 * time.Millisecond), Direction: "RX", LinkType: 1, Raw: buildEthIPv4TCP(dst, src, 502, 50000, 1, 112, TCPFlagRST|TCPFlagACK, nil)},
		},
	})
	if rstTL.Verdict != VerdictNetworkRST || rstTL.RSTCount != 1 {
		t.Fatalf("expected VerdictNetworkRST with 1 RST, got verdict=%s rst=%d", rstTL.Verdict, rstTL.RSTCount)
	}
	if !strings.Contains(rstTL.FormatReport(), "RST") {
		t.Fatalf("expected report to mention RST, got:\n%s", rstTL.FormatReport())
	}

	// 2. TCP retransmission during app timeout -> NETWORK_RETRANSMIT.
	retransTL := BuildDualTrackTimeline(TimelineInput{
		SessionID: 2,
		AppFrames: []TimelineAppFrame{
			{Timestamp: t0, Direction: "TX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "SENT", Raw: mbReq},
			{Timestamp: t0.Add(1 * time.Second), Direction: "RX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "TIMEOUT", ErrText: "i/o timeout"},
		},
		NetworkFrames: []TimelineNetworkFrame{
			{Timestamp: t0.Add(1 * time.Millisecond), Direction: "TX", LinkType: 1, Raw: buildEthIPv4TCP(src, dst, 50001, 502, 500, 1, TCPFlagPSH|TCPFlagACK, mbReq)},
			{Timestamp: t0.Add(250 * time.Millisecond), Direction: "TX", LinkType: 1, Raw: buildEthIPv4TCP(src, dst, 50001, 502, 500, 1, TCPFlagPSH|TCPFlagACK, mbReq)},
		},
	})
	if retransTL.Verdict != VerdictNetworkRetransmit || retransTL.RetransmitCount != 1 {
		t.Fatalf("expected VerdictNetworkRetransmit with 1 retransmit, got verdict=%s retrans=%d", retransTL.Verdict, retransTL.RetransmitCount)
	}

	// 3. Clean TCP delivery + Modbus exception -> PROTOCOL_EXCEPTION.
	excTL := BuildDualTrackTimeline(TimelineInput{
		SessionID: 3,
		AppFrames: []TimelineAppFrame{
			{Timestamp: t0, Direction: "TX", Slave: 1, Function: 3, Address: 999, Count: 1, Status: "SENT", Raw: mbReq},
			{Timestamp: t0.Add(15 * time.Millisecond), Direction: "RX", Slave: 1, Function: 0x83, Address: 999, Count: 1, Status: "EXCEPTION", ErrText: "异常 02 非法数据地址"},
		},
		NetworkFrames: []TimelineNetworkFrame{
			{Timestamp: t0.Add(1 * time.Millisecond), Direction: "TX", LinkType: 1, Raw: buildEthIPv4TCP(src, dst, 50002, 502, 700, 1, TCPFlagPSH|TCPFlagACK, mbReq)},
			{Timestamp: t0.Add(14 * time.Millisecond), Direction: "RX", LinkType: 1, Raw: buildEthIPv4TCP(dst, src, 502, 50002, 1, 712, TCPFlagPSH|TCPFlagACK, []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x03, 0x01, 0x83, 0x02})},
		},
	})
	if excTL.Verdict != VerdictProtocolException {
		t.Fatalf("expected VerdictProtocolException, got %s", excTL.Verdict)
	}

	// 4. Clean TCP delivery + app timeout (no RST/FIN/Retransmit) -> SLAVE_TIMEOUT.
	slaveTL := BuildDualTrackTimeline(TimelineInput{
		SessionID: 4,
		AppFrames: []TimelineAppFrame{
			{Timestamp: t0, Direction: "TX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "SENT", Raw: mbReq},
			{Timestamp: t0.Add(1 * time.Second), Direction: "RX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "TIMEOUT", ErrText: "响应超时"},
		},
		NetworkFrames: []TimelineNetworkFrame{
			{Timestamp: t0.Add(1 * time.Millisecond), Direction: "TX", LinkType: 1, Raw: buildEthIPv4TCP(src, dst, 50003, 502, 900, 1, TCPFlagPSH|TCPFlagACK, mbReq)},
			{Timestamp: t0.Add(4 * time.Millisecond), Direction: "RX", LinkType: 1, Raw: buildEthIPv4TCP(dst, src, 502, 50003, 1, 912, TCPFlagACK, nil)},
		},
	})
	if slaveTL.Verdict != VerdictSlaveTimeout {
		t.Fatalf("expected VerdictSlaveTimeout, got %s", slaveTL.Verdict)
	}

	// 5. App fault without any network capture -> INSUFFICIENT_NETWORK.
	noNetTL := BuildDualTrackTimeline(TimelineInput{
		SessionID: 5,
		AppFrames: []TimelineAppFrame{
			{Timestamp: t0, Direction: "RX", Slave: 1, Function: 3, Status: "TIMEOUT", ErrText: "timeout"},
		},
	})
	if noNetTL.Verdict != VerdictInsufficientNetwork {
		t.Fatalf("expected VerdictInsufficientNetwork, got %s", noNetTL.Verdict)
	}
}

func TestDiagnosticBundleIncludesDualTrackTimeline(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	mbReq := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x00, 0x00, 0x00, 0x0A}
	tl := BuildDualTrackTimeline(TimelineInput{
		SessionID: 9,
		AppFrames: []TimelineAppFrame{
			{Timestamp: t0, Direction: "TX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "SENT", Raw: mbReq},
			{Timestamp: t0.Add(120 * time.Millisecond), Direction: "RX", Slave: 1, Function: 3, Address: 0, Count: 10, Status: "TIMEOUT", ErrText: "connection reset by peer"},
		},
		NetworkFrames: []TimelineNetworkFrame{
			{Timestamp: t0.Add(2 * time.Millisecond), Direction: "TX", LinkType: 1, Raw: buildEthIPv4TCP([4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, 51000, 502, 10, 1, TCPFlagPSH|TCPFlagACK, mbReq)},
			{Timestamp: t0.Add(40 * time.Millisecond), Direction: "RX", LinkType: 1, Raw: buildEthIPv4TCP([4]byte{10, 0, 0, 2}, [4]byte{10, 0, 0, 1}, 502, 51000, 1, 22, TCPFlagRST|TCPFlagACK, nil)},
		},
	})

	withTL := BuildDiagnosticBundle(BundleBuildInput{
		Point:       SnapshotItem{Key: PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"}, DataType: "UINT16", Quality: "timeout"},
		DualTrack:   &tl,
		GeneratedAt: t0.Add(time.Second),
	})
	prompt := withTL.FormatPromptContext()
	if !strings.Contains(prompt, "[.mbraw + PCAPNG 双轨时间线诊断]") || !strings.Contains(prompt, "NETWORK_RST") {
		t.Fatalf("expected DiagnosticBundle prompt to include dual-track report, got:\n%s", prompt)
	}

	withoutTL := BuildDiagnosticBundle(BundleBuildInput{
		Point:       SnapshotItem{Key: PointKey{SlaveID: 1, Area: "holding", Offset: 0, Name: "供温"}, DataType: "UINT16", Quality: "ok"},
		GeneratedAt: t0.Add(time.Second),
	})
	if strings.Contains(withoutTL.FormatPromptContext(), "[.mbraw + PCAPNG 双轨时间线诊断]") {
		t.Fatalf("did not expect dual-track section when DualTrack is nil")
	}
}
