package regsearch

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"modbus-ai-studio/internal/modbus"
)

// EncodeSnapshot uses the same compact, bounded JSON on all three clients.
func EncodeSnapshot(snap Snapshot) ([]byte, error) {
	if snap.Version == 0 {
		snap.Version = SnapshotVersion
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	if len(b) >= MaxSnapshotBytes {
		return nil, fmt.Errorf("搜索快照超过 %d MiB，请按站号或区域分批搜索", MaxSnapshotBytes>>20)
	}
	return append(b, '\n'), nil
}

func SaveSnapshot(path string, snap Snapshot) error {
	b, err := EncodeSnapshot(snap)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// LoadSnapshot reads a regular Snapshot JSON file (bounded by MaxSnapshotBytes).
func LoadSnapshot(path string) (Snapshot, error) {
	f, err := os.Open(path)
	if err != nil {
		return Snapshot{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return Snapshot{}, errors.New("搜索快照必须是普通文件")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSnapshotBytes+1))
	if err != nil {
		return Snapshot{}, err
	}
	if len(data) > MaxSnapshotBytes {
		return Snapshot{}, fmt.Errorf("搜索快照超过 %d 字节上限", MaxSnapshotBytes)
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Snapshot{}, fmt.Errorf("搜索快照 JSON 无效：%w", err)
	}
	if snap.Version != SnapshotVersion {
		return Snapshot{}, fmt.Errorf("不支持的搜索快照版本 %d", snap.Version)
	}
	return snap, nil
}

// ExportDraftCSV exports the currently filtered view as UTF-8 BOM CRLF CSV compatible
// with the application's point-table schema while neutralizing spreadsheet formula prefixes.
func ExportDraftCSV(view FilterView) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("\uFEFF")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true

	header := []string{"地址", "名称", "类型", "字节序", "倍率", "单位", "读写", "最小", "最大", "枚举", "长度", "从站ID", "当前值", "十六进制", "说明"}
	if view.Filter.ErrorsOnly {
		errHeader := []string{"站号", "区域", "起始地址", "结束地址", "数量", "区间", "状态", "异常码"}
		if err := w.Write(errHeader); err != nil {
			return nil, err
		}
		for _, sp := range view.Spans {
			excStr := ""
			if sp.ExcCode != 0 {
				excStr = fmt.Sprintf("0x%02X", sp.ExcCode)
			}
			row := []string{
				strconv.Itoa(int(sp.Slave)),
				escapeCSVFormula(sp.AreaName),
				strconv.Itoa(int(sp.Start)),
				strconv.Itoa(int(sp.End)),
				strconv.Itoa(sp.Count),
				escapeCSVFormula(sp.RefSpan),
				escapeCSVFormula(string(sp.State)),
				excStr,
			}
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	if len(view.Candidates) > 0 {
		for _, c := range view.Candidates {
			rw := "R"
			if c.Area.Writable() {
				rw = "RW"
			}
			note := ""
			if c.ToggleMask != 0 {
				note = BitLabel(c.ToggleMask)
			} else if c.BatchOnly && c.Zero {
				note = "批量可读全0（建议逐点验证）"
			} else if c.Changed {
				note = "二次筛选变化"
			}
			scaleStr := "1"
			if c.Scale != 0 {
				scaleStr = strconv.FormatFloat(c.Scale, 'g', -1, 64)
			}
			name := fmt.Sprintf("S%d_%s_%s", c.Slave, c.AreaName, c.Ref)
			dt := string(c.Type)
			if dt == "" || dt == "HEX" {
				dt = string(modbus.TypeUint16)
			}
			strLen := ""
			if dt == "STRING" {
				strLen = strconv.Itoa(max(2, len(c.ValueText)))
			}
			row := []string{
				escapeCSVFormula(c.Ref),
				escapeCSVFormula(name),
				escapeCSVFormula(dt),
				escapeCSVFormula(string(c.Order)),
				escapeCSVFormula(scaleStr),
				"",
				rw,
				"", "", "",
				strLen,
				strconv.Itoa(int(c.Slave)),
				escapeCSVFormula(c.ValueText),
				escapeCSVFormula(c.Hex),
				escapeCSVFormula(note),
			}
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}
	} else {
		for _, e := range view.Entries {
			if e.Status != "ok" {
				continue
			}
			rw := "R"
			if e.Area.Writable() {
				rw = "RW"
			}
			dt := string(modbus.TypeUint16)
			ord := string(modbus.OrderAB)
			if isBitArea(e.Area) {
				dt = string(modbus.TypeBool)
				ord = ""
			}
			note := ""
			if e.ToggleMask != 0 {
				note = BitLabel(e.ToggleMask)
			} else if e.BatchOnly && e.Zero {
				note = "批量可读全0（建议逐点验证）"
			} else if e.Changed {
				note = "二次筛选变化"
			}
			name := fmt.Sprintf("S%d_%s_%s", e.Slave, e.AreaName, e.Ref)
			row := []string{
				escapeCSVFormula(e.Ref),
				escapeCSVFormula(name),
				dt,
				ord,
				"1",
				"",
				rw,
				"", "", "", "",
				strconv.Itoa(int(e.Slave)),
				strconv.FormatUint(uint64(e.Raw), 10),
				fmt.Sprintf("%04X", e.Raw),
				escapeCSVFormula(note),
			}
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isPlainDecimal(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
		if i == len(s) {
			return false
		}
	}
	digits, dot := false, false
	for ; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits = true
		} else if c == '.' && !dot {
			dot = true
		} else if (c == 'e' || c == 'E') && digits {
			i++
			if i < len(s) && (s[i] == '+' || s[i] == '-') {
				i++
			}
			expDigits := false
			for ; i < len(s); i++ {
				if s[i] < '0' || s[i] > '9' {
					return false
				}
				expDigits = true
			}
			return expDigits
		} else {
			return false
		}
	}
	return digits
}

func escapeCSVFormula(s string) string {
	if s == "" {
		return s
	}
	if s[0] == '\t' || s[0] == '\r' {
		return "'" + s
	}
	t := strings.TrimSpace(s)
	if t != "" && strings.ContainsAny(t[:1], "=+-@") && !isPlainDecimal(t) {
		return "'" + s
	}
	return s
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return s
}

// ExportMarkdownReport renders a human-readable Chinese Markdown report of the search snapshot
// and currently filtered results, suitable for tickets, handover docs, and offline review.
func ExportMarkdownReport(snap Snapshot, view FilterView) []byte {
	var b strings.Builder
	b.WriteString("# Modbus 站号与寄存器只读搜索报告\n\n")
	if !snap.CreatedAt.IsZero() {
		fmt.Fprintf(&b, "- **生成时间**：%s\n", snap.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	}
	modeText := string(snap.Spec.Mode)
	if modeText == "" {
		modeText = "segmented"
	}
	stratText := string(snap.Summary.Strategy)
	if stratText == "" {
		stratText = string(snap.Spec.Strategy)
	}
	preset := view.Filter.Preset
	if preset == "" {
		preset = "all"
	}
	fmt.Fprintf(&b, "- **扫描模式**：`%s`（策略：`%s`）\n", escapeMDCell(modeText), escapeMDCell(stratText))
	fmt.Fprintf(&b, "- **当前筛选**：`%s`", escapeMDCell(preset))
	if view.Filter.Text != "" {
		fmt.Fprintf(&b, " · 关键词：`%s`", escapeMDCell(view.Filter.Text))
	}
	b.WriteString("\n\n")

	b.WriteString("## 汇总统计\n\n")
	b.WriteString("| 指标 | 数值 |\n|---|---|\n")
	fmt.Fprintf(&b, "| 扫描站号数 | %d |\n", snap.Summary.SlavesScanned)
	fmt.Fprintf(&b, "| 总请求数 | %d |\n", snap.Summary.Requests)
	fmt.Fprintf(&b, "| 可用测点 | %d |\n", snap.Summary.ReadableEntries)
	fmt.Fprintf(&b, "| 非 0 测点 | %d |\n", snap.Summary.NonZeroEntries)
	fmt.Fprintf(&b, "| 全 0 测点 | %d |\n", snap.Summary.ZeroEntries)
	fmt.Fprintf(&b, "| 异常段数 | %d |\n", snap.Summary.ErrorSpans)
	fmt.Fprintf(&b, "| 匹配候选数 | %d |\n", snap.Summary.Candidates)
	if snap.Summary.Canceled {
		b.WriteString("| 完成状态 | 已中断（可断点续扫） |\n")
	} else {
		b.WriteString("| 完成状态 | 已完成 |\n")
	}
	b.WriteString("\n")

	if len(snap.SlaveHits) > 0 {
		b.WriteString("## 阶段 1 发现站号\n\n")
		b.WriteString("| 站号 | 命中试探 | RTT (ms) | 说明 |\n|---|---|---|---|\n")
		for _, h := range snap.SlaveHits {
			fmt.Fprintf(&b, "| %d | %s | %.1f | %s |\n", h.Slave, escapeMDCell(h.Probe), h.RTTMS, escapeMDCell(h.Note))
		}
		b.WriteString("\n")
	}

	const maxMDRows = 2000
	b.WriteString("## 当前筛选结果\n\n")
	if view.Filter.ErrorsOnly {
		if len(view.Spans) == 0 {
			b.WriteString("_无异常段。_\n\n")
		} else {
			b.WriteString("| 站号 | 区域 | 区间 | 数量 | 状态 | 异常码 |\n|---|---|---|---|---|---|\n")
			for i, sp := range view.Spans {
				if i >= maxMDRows {
					fmt.Fprintf(&b, "\n> 共 %d 条异常段，Markdown 报告仅展示前 %d 条，完整内容请导出 CSV。\n\n", len(view.Spans), maxMDRows)
					break
				}
				exc := "—"
				if sp.ExcCode != 0 {
					exc = fmt.Sprintf("0x%02X", sp.ExcCode)
				}
				fmt.Fprintf(&b, "| %d | %s | %s | %d | %s | %s |\n",
					sp.Slave, escapeMDCell(sp.AreaName), escapeMDCell(sp.RefSpan), sp.Count, escapeMDCell(string(sp.State)), exc)
			}
			b.WriteString("\n")
		}
	} else if len(view.Candidates) > 0 {
		b.WriteString("| 站号 | 区域 | 地址 | 类型 | 字节序 | 倍率 | 值 | Hex | 标记 |\n|---|---|---|---|---|---|---|---|---|\n")
		for i, c := range view.Candidates {
			if i >= maxMDRows {
				fmt.Fprintf(&b, "\n> 共 %d 条匹配项，Markdown 报告仅展示前 %d 条，完整内容请导出 CSV。\n\n", len(view.Candidates), maxMDRows)
				break
			}
			sc := "1"
			if c.Scale != 0 {
				sc = strconv.FormatFloat(c.Scale, 'g', -1, 64)
			}
			note := ""
			if c.Changed {
				note = fmt.Sprintf("变化 (%s -> %s)", c.PrevValueText, c.ValueText)
			} else if c.BatchOnly && c.Zero {
				note = "批量全0"
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s | %s | `%s` | %s |\n",
				c.Slave, escapeMDCell(c.AreaName), escapeMDCell(c.Ref), escapeMDCell(string(c.Type)),
				escapeMDCell(string(c.Order)), sc, escapeMDCell(c.ValueText), escapeMDCell(c.Hex), escapeMDCell(note))
		}
		b.WriteString("\n")
	} else if len(view.Entries) > 0 {
		b.WriteString("| 站号 | 区域 | 地址 | 原始值 | Hex | 标记 |\n|---|---|---|---|---|---|\n")
		for i, e := range view.Entries {
			if i >= maxMDRows {
				fmt.Fprintf(&b, "\n> 共 %d 条测点，Markdown 报告仅展示前 %d 条，完整内容请导出 CSV。\n\n", len(view.Entries), maxMDRows)
				break
			}
			note := ""
			if e.Changed {
				note = "变化"
			} else if e.BatchOnly && e.Zero {
				note = "批量全0"
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %d | `%04X` | %s |\n",
				e.Slave, escapeMDCell(e.AreaName), escapeMDCell(e.Ref), e.Raw, e.Raw, escapeMDCell(note))
		}
		b.WriteString("\n")
	} else {
		b.WriteString("_当前筛选条件下无匹配项。_\n\n")
	}

	if len(snap.Spans) > 0 && !view.Filter.ErrorsOnly {
		b.WriteString("## 地址区间概览\n\n")
		b.WriteString("| 站号 | 区域 | 区间 | 数量 | 状态 | 非 0 / 全 0 |\n|---|---|---|---|---|---|\n")
		for i, sp := range snap.Spans {
			if i >= 500 {
				fmt.Fprintf(&b, "\n> 共 %d 个区间，已截断展示前 500 个。\n", len(snap.Spans))
				break
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %d | %s | %d / %d |\n",
				sp.Slave, escapeMDCell(sp.AreaName), escapeMDCell(sp.RefSpan), sp.Count,
				escapeMDCell(string(sp.State)), sp.NonZeroCount, sp.ZeroCount)
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

// FormatClipboardText formats the current filtered view as tab-separated lines for pasting into Excel or chat.
func FormatClipboardText(view FilterView) string {
	var b strings.Builder
	clean := func(s string) string {
		return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(s)
	}
	if view.Filter.ErrorsOnly {
		b.WriteString("站号\t区域\t区间\t数量\t状态\t异常码\n")
		for _, sp := range view.Spans {
			exc := ""
			if sp.ExcCode != 0 {
				exc = fmt.Sprintf("0x%02X", sp.ExcCode)
			}
			fmt.Fprintf(&b, "%d\t%s\t%s\t%d\t%s\t%s\n", sp.Slave, clean(sp.AreaName), clean(sp.RefSpan), sp.Count, clean(string(sp.State)), exc)
		}
		return b.String()
	}
	if len(view.Candidates) > 0 {
		b.WriteString("站号\t区域\t地址\t类型\t字节序\t倍率\t当前值\tHex\t标记\n")
		for _, c := range view.Candidates {
			sc := "1"
			if c.Scale != 0 {
				sc = strconv.FormatFloat(c.Scale, 'g', -1, 64)
			}
			note := ""
			if c.Changed {
				note = fmt.Sprintf("变化(%s->%s)", c.PrevValueText, c.ValueText)
			} else if c.BatchOnly && c.Zero {
				note = "批量全0"
			}
			fmt.Fprintf(&b, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				c.Slave, clean(c.AreaName), clean(c.Ref), clean(string(c.Type)), clean(string(c.Order)), sc, clean(c.ValueText), clean(c.Hex), clean(note))
		}
		return b.String()
	}
	b.WriteString("站号\t区域\t地址\t原始值\tHex\t标记\n")
	for _, e := range view.Entries {
		if e.Status != "ok" {
			continue
		}
		note := ""
		if e.Changed {
			note = "变化"
		} else if e.BatchOnly && e.Zero {
			note = "批量全0"
		}
		fmt.Fprintf(&b, "%d\t%s\t%s\t%d\t%04X\t%s\n", e.Slave, clean(e.AreaName), clean(e.Ref), e.Raw, e.Raw, clean(note))
	}
	return b.String()
}

// BitLabel lists the surviving bits from least to most significant.
func BitLabel(mask uint16) string {
	var bits []string
	for i := 0; i < 16; i++ {
		if mask&(1<<i) != 0 {
			bits = append(bits, strconv.Itoa(i))
		}
	}
	return "Bit " + strings.Join(bits, ",")
}
