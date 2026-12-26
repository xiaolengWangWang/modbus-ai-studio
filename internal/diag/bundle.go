package diag

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// PacketFrame is a lightweight, GUI-free representation of a recorded Modbus frame
// used for diagnostic context assembly around a target PacketID.
type PacketFrame struct {
	ID        int64
	Timestamp time.Time
	Direction string // TX / RX / SYS
	RawHex    string
	Summary   string
	ErrText   string
}

// PacketContextProvider abstracts SQLite or in-memory packet lookups so bundle assembly
// can be unit-tested without opening a database or UI.
type PacketContextProvider interface {
	ContextAroundPacket(packetID int64, radius int) ([]PacketFrame, error)
}

// PacketContextFunc adapts a plain function into a PacketContextProvider.
type PacketContextFunc func(packetID int64, radius int) ([]PacketFrame, error)

func (f PacketContextFunc) ContextAroundPacket(packetID int64, radius int) ([]PacketFrame, error) {
	if f == nil {
		return nil, nil
	}
	return f(packetID, radius)
}

// BundleBuildInput gathers point metadata, optional tracker/packet providers, and rule inputs
// to build a self-contained DiagnosticBundle for read-only AI inspection.
type BundleBuildInput struct {
	Point         SnapshotItem
	RuleInput     PointDiagnosticInput
	Tracker       *ChangeTracker
	HistoryLimit  int // Default: 5
	PacketID      int64
	ContextRadius int // Default: 5 (+/- radius frames around PacketID)
	Packets       PacketContextProvider
	DualTrack     *DualTrackTimeline
	LinkHealth    *LinkHealthReport `json:",omitempty"`
	GeneratedAt   time.Time
}

// DiagnosticBundle packages structured facts, deterministic rule findings, recent changes,
// and surrounding frames for read-only AI diagnostic analysis.
type DiagnosticBundle struct {
	GeneratedAt   time.Time
	Target        PointKey
	PointMeta     SnapshotItem
	RuleFindings  []RuleFinding
	RecentChanges []CellHighlightState
	ContextFrames []PacketFrame
	PacketLookup  string
	DualTrack     *DualTrackTimeline
	LinkHealth    *LinkHealthReport `json:",omitempty"`
}

// BuildDiagnosticBundle assembles a DiagnosticBundle without mutating inputs.
func BuildDiagnosticBundle(in BundleBuildInput) DiagnosticBundle {
	genAt := in.GeneratedAt
	if genAt.IsZero() {
		genAt = time.Now()
	}

	meta := cloneSnapshotItem(in.Point)
	key := normalizePointKey(meta.Key)
	if key == (PointKey{}) {
		key = normalizePointKey(in.RuleInput.Key)
		meta.Key = key
	}

	ruleIn := in.RuleInput
	ruleIn.Key = key
	if ruleIn.DataType == "" {
		ruleIn.DataType = meta.DataType
	}
	if ruleIn.Endian == "" {
		ruleIn.Endian = meta.Endian
	}
	if !ruleIn.HasScale && meta.Scale != 0 {
		ruleIn.Scale = meta.Scale
		ruleIn.HasScale = true
	}
	if ruleIn.Unit == "" {
		ruleIn.Unit = meta.Unit
	}
	if len(ruleIn.CurrRawRegs) == 0 && len(meta.RawRegs) > 0 {
		ruleIn.CurrRawRegs = append([]uint16(nil), meta.RawRegs...)
	}
	if !ruleIn.HasCurrNum && meta.HasNumeric {
		ruleIn.CurrNumeric = meta.NumericValue
		ruleIn.HasCurrNum = true
	}
	if ruleIn.Quality == "" {
		ruleIn.Quality = meta.Quality
	}

	pktID := in.PacketID
	if pktID <= 0 {
		pktID = ruleIn.PacketID
	}
	if pktID <= 0 {
		pktID = meta.PacketID
	}
	ruleIn.PacketID = pktID

	bundle := DiagnosticBundle{
		GeneratedAt:  genAt,
		Target:       key,
		PointMeta:    meta,
		RuleFindings: EvaluatePointRules(ruleIn),
	}

	if in.Tracker != nil {
		histLimit := in.HistoryLimit
		if histLimit <= 0 {
			histLimit = 5
		}
		bundle.RecentChanges = in.Tracker.RecentChangesFor(key, histLimit)
	}

	radius := in.ContextRadius
	if radius <= 0 {
		radius = 5
	}

	if pktID <= 0 {
		bundle.PacketLookup = "未关联具体报文序号"
	} else if in.Packets == nil {
		bundle.PacketLookup = fmt.Sprintf("关联报文 #%d（未配置报文查询提供器）", pktID)
	} else {
		frames, err := in.Packets.ContextAroundPacket(pktID, radius)
		if err != nil {
			bundle.PacketLookup = fmt.Sprintf("关联报文 #%d 上下文查询失败: %v", pktID, err)
		} else {
			bundle.ContextFrames = append([]PacketFrame(nil), frames...)
			bundle.PacketLookup = fmt.Sprintf("关联报文 #%d（共 %d 条上下文帧）", pktID, len(bundle.ContextFrames))
		}
	}

	if in.LinkHealth != nil {
		h := *in.LinkHealth
		h.Findings = slices.Clone(h.Findings)
		h.Profiles = slices.Clone(h.Profiles)
		for i := range h.Profiles {
			h.Profiles[i].ExceptionCodes = maps.Clone(h.Profiles[i].ExceptionCodes)
		}
		bundle.LinkHealth = &h
	}
	if in.DualTrack != nil {
		tlCopy := *in.DualTrack
		tlCopy.Events = append([]TimelineEvent(nil), in.DualTrack.Events...)
		tlCopy.Evidence = append([]string(nil), in.DualTrack.Evidence...)
		bundle.DualTrack = &tlCopy
	}

	return bundle
}

// FormatPromptContext renders a DiagnosticBundle into a clear, structured read-only text block
// ready to be previewed and attached to AI diagnostic requests.
func (b DiagnosticBundle) FormatPromptContext() string {
	var sb strings.Builder

	sb.WriteString("[只读诊断上下文]\n")
	sb.WriteString(fmt.Sprintf("目标点位: %s\n", singleLine(formatPointTarget(b.Target))))
	sb.WriteString(fmt.Sprintf("数据类型: %s | 字节序: %s | 倍率: %g | 单位: %s | 质量: %s\n",
		emptyOr(b.PointMeta.DataType, "-"),
		emptyOr(b.PointMeta.Endian, "-"),
		b.PointMeta.Scale,
		emptyOr(b.PointMeta.Unit, "-"),
		emptyOr(b.PointMeta.Quality, "ok"),
	))
	sb.WriteString(fmt.Sprintf("当前值: %s | 原始 Hex: %s\n",
		emptyOr(b.PointMeta.ScaledText, "-"),
		emptyOr(b.PointMeta.HexText, formatRegsHex(b.PointMeta.RawRegs)),
	))

	sb.WriteString(fmt.Sprintf("\n[本地规则预判（%d 条）]\n", len(b.RuleFindings)))
	if len(b.RuleFindings) == 0 {
		sb.WriteString("- 未触发已知异常规则\n")
	} else {
		for _, f := range b.RuleFindings {
			sb.WriteString(fmt.Sprintf("- [%s/%s] %s | 证据: %s | 建议: %s\n",
				strings.ToUpper(string(f.Severity)), singleLine(f.RuleID), singleLine(f.Title), singleLine(f.Evidence), singleLine(f.Suggestion)))
		}
	}

	sb.WriteString(fmt.Sprintf("\n[近期变化记录（%d 条）]\n", len(b.RecentChanges)))
	if len(b.RecentChanges) == 0 {
		sb.WriteString("- 无近期变化记录\n")
	} else {
		for _, ch := range b.RecentChanges {
			sb.WriteString(fmt.Sprintf("- [%s] %s -> %s (pkt=%d @ %s)\n",
				ch.Direction.String(), singleLine(ch.PrevScaled), singleLine(ch.CurrScaled), ch.PacketID, ch.ChangedAt.Format("15:04:05.000")))
		}
	}

	sb.WriteString(fmt.Sprintf("\n[关联报文上下文（%s）]\n", emptyOr(b.PacketLookup, "无")))
	if len(b.ContextFrames) == 0 {
		sb.WriteString("- 无可用报文帧\n")
	} else {
		for _, fr := range b.ContextFrames {
			line := fmt.Sprintf("- #%d [%s] %s | %s", fr.ID, singleLine(fr.Direction), fr.Timestamp.Format("15:04:05.000"), singleLine(fr.RawHex))
			if s := singleLine(fr.Summary); s != "" {
				line += " | " + s
			}
			if s := singleLine(fr.ErrText); s != "" {
				line += " | ERR: " + s
			}
			sb.WriteString(line + "\n")
		}
	}

	if b.LinkHealth != nil {
		sb.WriteString("\n[链路质量 · 当前会话汇总，非历史点位采样]\n")
		sb.WriteString(b.LinkHealth.Format(&b.Target.SlaveID))
		sb.WriteString("\n")
	}
	if b.DualTrack != nil {
		sb.WriteString("\n")
		sb.WriteString(b.DualTrack.FormatReport())
	}

	return sb.String()
}

var singleLineReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

func singleLine(s string) string {
	return singleLineReplacer.Replace(strings.TrimSpace(s))
}

func emptyOr(s, fallback string) string {
	if s = singleLine(s); s == "" {
		return fallback
	}
	return s
}
