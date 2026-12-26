package diag

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// RuleSeverity classifies the urgency of a deterministic diagnostic finding.
type RuleSeverity string

const (
	SeverityInfo  RuleSeverity = "info"
	SeverityWarn  RuleSeverity = "warn"
	SeverityError RuleSeverity = "error"
)

// RuleFinding is a deterministic, zero-latency diagnostic observation derived from
// protocol exceptions, frame/quality signals, register values, or point metadata.
type RuleFinding struct {
	RuleID     string
	Severity   RuleSeverity
	Title      string
	Evidence   string
	Suggestion string
}

// PointDiagnosticInput supplies point metadata, current/previous readings, and protocol
// context for deterministic rule evaluation.
type PointDiagnosticInput struct {
	Key           PointKey
	DataType      string
	Endian        string
	Scale         float64
	HasScale      bool
	Unit          string
	MinVal        float64
	HasMin        bool
	MaxVal        float64
	HasMax        bool
	PrevRawRegs   []uint16
	CurrRawRegs   []uint16
	PrevNumeric   float64
	HasPrevNum    bool
	CurrNumeric   float64
	HasCurrNum    bool
	Quality       string
	ExceptionCode uint8
	HasException  bool
	PacketID      int64
}

var modbusExceptionHints = map[uint8]struct {
	title      string
	suggestion string
}{
	0x01: {
		title:      "Modbus 异常码 0x01：非法功能码",
		suggestion: "确认从站固件或设备手册是否支持当前功能码，检查地址区与功能码是否匹配。",
	},
	0x02: {
		title:      "Modbus 异常码 0x02：非法数据地址",
		suggestion: "核对起始偏移（0 起始 vs 1 起始）、寄存器数量边界及设备实际映射表。",
	},
	0x03: {
		title:      "Modbus 异常码 0x03：非法数据值",
		suggestion: "检查请求寄存器数量是否超出单帧上限，或写入/参数值是否超出设备允许范围。",
	},
	0x04: {
		title:      "Modbus 异常码 0x04：从站设备故障",
		suggestion: "从站执行请求时内部出错，请检查 PLC/仪表运行状态、传感器回路及总线负载。",
	},
}

// EvaluatePointRules runs deterministic rules on a single point input and returns
// findings in a stable order.
func EvaluatePointRules(in PointDiagnosticInput) []RuleFinding {
	var findings []RuleFinding

	// 1. Explicit Modbus exception code
	if in.HasException && in.ExceptionCode != 0 {
		if info, ok := modbusExceptionHints[in.ExceptionCode]; ok {
			findings = append(findings, RuleFinding{
				RuleID:     fmt.Sprintf("MODBUS_EX_%02X", in.ExceptionCode),
				Severity:   SeverityError,
				Title:      info.title,
				Evidence:   fmt.Sprintf("点位=%s · 异常码=0x%02X · 报文ID=%d", formatPointTarget(in.Key), in.ExceptionCode, in.PacketID),
				Suggestion: info.suggestion,
			})
		} else {
			findings = append(findings, RuleFinding{
				RuleID:     "MODBUS_EX_OTHER",
				Severity:   SeverityError,
				Title:      fmt.Sprintf("Modbus 异常响应（0x%02X）", in.ExceptionCode),
				Evidence:   fmt.Sprintf("点位=%s · 异常码=0x%02X · 报文ID=%d", formatPointTarget(in.Key), in.ExceptionCode, in.PacketID),
				Suggestion: "对照设备通信协议手册核查该扩展异常码含义及关联请求帧。",
			})
		}
	}

	// 2. Quality / transport / frame error signals
	q := strings.ToLower(strings.TrimSpace(in.Quality))
	if q != "" && q != "ok" {
		switch {
		case strings.Contains(q, "crc") || strings.Contains(q, "lrc") || strings.Contains(q, "checksum"):
			findings = append(findings, RuleFinding{
				RuleID:     "FRAME_CHECKSUM_ERR",
				Severity:   SeverityError,
				Title:      "检测到校验错误（CRC / LRC）",
				Evidence:   fmt.Sprintf("点位=%s · 质量状态=%s · 原始字=%s", formatPointTarget(in.Key), in.Quality, formatRegsHex(in.CurrRawRegs)),
				Suggestion: "排查 RS-485 屏蔽接地、终端电阻、波特率干扰或总线冲突；必要时结合 PCAPNG/EVR1 原始帧核对。",
			})
		case strings.Contains(q, "timeout") || strings.Contains(q, "超时"):
			findings = append(findings, RuleFinding{
				RuleID:     "REQUEST_TIMEOUT",
				Severity:   SeverityError,
				Title:      "请求响应超时",
				Evidence:   fmt.Sprintf("点位=%s · 质量状态=%s", formatPointTarget(in.Key), in.Quality),
				Suggestion: "检查从站站号、网络/串口连通性、响应超时阈值及轮询间隔是否过密。",
			})
		default:
			findings = append(findings, RuleFinding{
				RuleID:     "QUALITY_ABNORMAL",
				Severity:   SeverityWarn,
				Title:      "点位通信或解析质量异常",
				Evidence:   fmt.Sprintf("点位=%s · 质量状态=%s", formatPointTarget(in.Key), in.Quality),
				Suggestion: "查看关联报文与解析日志，确认寄存器长度、数据类型及从站响应状态。",
			})
		}
	}

	if (in.HasException && in.ExceptionCode != 0) || (q != "" && q != "ok") {
		return findings
	}

	// 3. FLOAT32 4-byte order sanity check across ABCD / CDAB / BADC / DCBA
	dt := strings.ToUpper(strings.TrimSpace(in.DataType))
	if (dt == "FLOAT32" || dt == "IEEE754_32") && len(in.CurrRawRegs) >= 2 {
		if f := checkFloat32WordOrder(in.CurrRawRegs[0], in.CurrRawRegs[1], in.Endian); f != nil {
			findings = append(findings, *f)
		}
	}

	// 4. Range limit check [MinVal, MaxVal]
	if in.HasCurrNum && !math.IsNaN(in.CurrNumeric) && !math.IsInf(in.CurrNumeric, 0) {
		unitSuffix := ""
		if strings.TrimSpace(in.Unit) != "" {
			unitSuffix = " " + strings.TrimSpace(in.Unit)
		}
		if in.HasMin && in.CurrNumeric < in.MinVal {
			findings = append(findings, RuleFinding{
				RuleID:     "VALUE_BELOW_MIN",
				Severity:   SeverityWarn,
				Title:      "当前值低于点表量程下限",
				Evidence:   fmt.Sprintf("当前值=%.4f%s < 下限=%.4f%s", in.CurrNumeric, unitSuffix, in.MinVal, unitSuffix),
				Suggestion: "确认点表量程下限、缩放倍率（Scale）及传感器实际工况是否合理。",
			})
		}
		if in.HasMax && in.CurrNumeric > in.MaxVal {
			findings = append(findings, RuleFinding{
				RuleID:     "VALUE_ABOVE_MAX",
				Severity:   SeverityWarn,
				Title:      "当前值超出点表量程上限",
				Evidence:   fmt.Sprintf("当前值=%.4f%s > 上限=%.4f%s", in.CurrNumeric, unitSuffix, in.MaxVal, unitSuffix),
				Suggestion: "确认点表量程上限、字节序/数据类型配置及设备是否存在超限或异常跳变。",
			})
		}
	}

	// 5. Sudden drop to zero from a non-zero previous value
	if in.HasPrevNum && in.HasCurrNum && in.PrevNumeric != 0 && in.CurrNumeric == 0 {
		findings = append(findings, RuleFinding{
			RuleID:     "SUDDEN_DROP_TO_ZERO",
			Severity:   SeverityWarn,
			Title:      "数值由非零突降至 0",
			Evidence:   fmt.Sprintf("前值=%.4f -> 当前=0", in.PrevNumeric),
			Suggestion: "排查设备是否重启/复位、采集链路中断补零、开关/阀位关闭或传感器掉线。",
		})
	}

	return findings
}

func checkFloat32WordOrder(r0, r1 uint16, currentEndian string) *RuleFinding {
	// Pack r0 (high word) and r1 (low word) in big-endian register wire order: [b0, b1, b2, b3].
	b0, b1 := byte(r0>>8), byte(r0)
	b2, b3 := byte(r1>>8), byte(r1)

	candidates := []struct {
		name string
		val  float32
	}{
		{"ABCD", math.Float32frombits(binary.BigEndian.Uint32([]byte{b0, b1, b2, b3}))},
		{"CDAB", math.Float32frombits(binary.BigEndian.Uint32([]byte{b2, b3, b0, b1}))},
		{"BADC", math.Float32frombits(binary.BigEndian.Uint32([]byte{b1, b0, b3, b2}))},
		{"DCBA", math.Float32frombits(binary.BigEndian.Uint32([]byte{b3, b2, b1, b0}))},
	}

	curName := strings.ToUpper(strings.TrimSpace(currentEndian))
	if curName == "" {
		curName = "ABCD"
	}

	var curVal float32
	var reasonable []string
	for _, c := range candidates {
		if c.name == curName {
			curVal = c.val
		}
		if !math.IsNaN(float64(c.val)) && !math.IsInf(float64(c.val), 0) &&
			math.Abs(float64(c.val)) >= 0.001 && math.Abs(float64(c.val)) <= 1e6 {
			reasonable = append(reasonable, fmt.Sprintf("%s=%g", c.name, c.val))
		}
	}

	curInvalid := math.IsNaN(float64(curVal)) || math.IsInf(float64(curVal), 0) ||
		(math.Abs(float64(curVal)) > 0 && (math.Abs(float64(curVal)) < 1e-6 || math.Abs(float64(curVal)) > 1e7))

	if curInvalid && len(reasonable) > 0 {
		return &RuleFinding{
			RuleID:     "FLOAT32_ENDIAN_SUSPECT",
			Severity:   SeverityWarn,
			Title:      "FLOAT32 字节序疑似不匹配",
			Evidence:   fmt.Sprintf("当前 %s=%g；合理量级候选：%s", curName, curVal, strings.Join(reasonable, " / ")),
			Suggestion: "尝试在点表或解析面板中切换字节序（如 ABCD / CDAB / BADC / DCBA）对比工程值。",
		}
	}
	return nil
}

func formatPointTarget(k PointKey) string {
	k = normalizePointKey(k)
	if k.Name != "" {
		return fmt.Sprintf("%s (Slave %d · %s:%d)", k.Name, k.SlaveID, k.Area, k.Offset)
	}
	return fmt.Sprintf("Slave %d · %s:%d", k.SlaveID, k.Area, k.Offset)
}
