package points

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	ImportSeverityError   = "error"
	ImportSeverityWarning = "warning"
)

// CSVDecodeOptions controls CSV encoding and delimiter detection/override.
type CSVDecodeOptions struct {
	// Encoding supports "", "auto", "utf-8", "gb18030" (and aliases "gbk", "gb2312").
	Encoding string
	// Separator overrides delimiter auto-detection when non-zero (e.g. ',', ';', '\t').
	Separator rune
}

// CSVDecodeResult captures decoded CSV text along with detected metadata.
type CSVDecodeResult struct {
	Text               string
	Encoding           string
	Separator          rune
	HasBOM             bool
	HasReplacementChar bool
}

// RegisterSpanItem describes a point's register occupancy for overlap checks.
type RegisterSpanItem struct {
	Line    int
	SlaveID uint8
	Region  string
	Name    string
	Start   uint32
	Span    uint32
}

// ImportRowDiagnostic represents a line-level error or warning produced during import validation.
type ImportRowDiagnostic struct {
	Line        int
	Name        string
	Address     string
	Severity    string
	Field       string
	Message     string
	OverlapLine int
}

// DecodeCSVBytes decodes CSV bytes with BOM/UTF-8/GB18030 detection (or explicit override)
// and infers the field delimiter unless overridden.
func DecodeCSVBytes(raw []byte, opts CSVDecodeOptions) (CSVDecodeResult, error) {
	hasBOM := bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	body := raw
	if hasBOM {
		body = raw[3:]
	}

	enc := strings.ToLower(strings.TrimSpace(opts.Encoding))
	var (
		text        string
		detectedEnc string
	)

	switch enc {
	case "", "auto":
		if hasBOM || utf8.Valid(body) {
			text = string(body)
			detectedEnc = "utf-8"
		} else {
			decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(body)
			if err != nil {
				return CSVDecodeResult{}, fmt.Errorf("自动识别 GB18030 解码失败: %w", err)
			}
			text = string(decoded)
			detectedEnc = "gb18030"
		}
	case "utf-8", "utf8":
		if !utf8.Valid(body) {
			return CSVDecodeResult{}, errors.New("文件内容不是有效的 UTF-8 编码，请尝试切换为 GB18030")
		}
		text = string(body)
		detectedEnc = "utf-8"
	case "gb18030", "gbk", "gb2312":
		decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(body)
		if err != nil {
			return CSVDecodeResult{}, fmt.Errorf("GB18030 解码失败: %w", err)
		}
		text = string(decoded)
		detectedEnc = "gb18030"
	default:
		return CSVDecodeResult{}, fmt.Errorf("不支持的 CSV 编码: %s", opts.Encoding)
	}

	sep := opts.Separator
	if sep == 0 {
		sep = DetectCSVDelimiter(text)
	}

	return CSVDecodeResult{
		Text:               text,
		Encoding:           detectedEnc,
		Separator:          sep,
		HasBOM:             hasBOM,
		HasReplacementChar: strings.ContainsRune(text, utf8.RuneError),
	}, nil
}

// DetectCSVDelimiter infers the most likely delimiter among ',', ';', and '\t'
// while ignoring empty lines, '#' comment lines, and quoted delimiters.
func DetectCSVDelimiter(sample string) rune {
	candidates := []rune{',', ';', '\t'}
	dataLines := make([]string, 0, 10)
	for raw := range strings.SplitSeq(sample, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		dataLines = append(dataLines, trimmed)
		if len(dataLines) >= 10 {
			break
		}
	}
	if len(dataLines) == 0 {
		return ','
	}

	bestRune := ','
	bestScore := -1
	for _, sep := range candidates {
		headerCount := countUnquotedDelimiter(dataLines[0], sep)
		if headerCount == 0 {
			continue
		}
		score := headerCount * 10
		for _, line := range dataLines[1:] {
			c := countUnquotedDelimiter(line, sep)
			if c == headerCount {
				score += 5
			} else if c > 0 {
				score += 1
			}
		}
		if score > bestScore {
			bestScore = score
			bestRune = sep
		}
	}
	return bestRune
}

func countUnquotedDelimiter(line string, sep rune) int {
	inQuotes := false
	count := 0
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '"' {
			if inQuotes && i+1 < len(runes) && runes[i+1] == '"' {
				i++
				continue
			}
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && r == sep {
			count++
		}
	}
	return count
}

// RegisterSpanForDataType returns the number of 16-bit registers occupied by a Modbus data type.
func RegisterSpanForDataType(dataType string, byteLen int) uint32 {
	switch strings.ToUpper(strings.TrimSpace(dataType)) {
	case "INT32", "UINT32", "FLOAT32", "DWORD", "REAL", "DINT", "UDINT", "LONG", "ULONG", "FLOAT":
		return 2
	case "INT64", "UINT64", "FLOAT64", "LWORD", "LREAL", "DOUBLE", "LINT", "ULINT", "QWORD":
		return 4
	case "STRING", "ASCII", "UTF8":
		if byteLen > 0 {
			regs := (uint64(byteLen) + 1) / 2
			if regs > 65536 {
				return 65536
			}
			return uint32(regs)
		}
		return 1
	default:
		return 1
	}
}

func normalizeSpanRegion(region string) string {
	r := strings.ToLower(strings.TrimSpace(region))
	switch r {
	case "0x", "coil", "coils":
		return "coil"
	case "1x", "discrete", "discrete_input", "discrete_inputs", "di":
		return "discrete"
	case "3x", "input", "input_register", "input_registers", "ir":
		return "input"
	case "4x", "holding", "holding_register", "holding_registers", "hr":
		return "holding"
	default:
		return r
	}
}

// DetectRegisterSpanOverlaps detects overlapping register intervals [Start, Start+Span)
// within the same (SlaveID, Region) group and returns warning-level diagnostics.
func DetectRegisterSpanOverlaps(items []RegisterSpanItem) []ImportRowDiagnostic {
	if len(items) < 2 {
		return nil
	}

	sorted := make([]RegisterSpanItem, len(items))
	copy(sorted, items)
	for i := range sorted {
		if sorted[i].Span == 0 {
			sorted[i].Span = 1
		}
		sorted[i].Region = normalizeSpanRegion(sorted[i].Region)
	}

	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].SlaveID != sorted[j].SlaveID {
			return sorted[i].SlaveID < sorted[j].SlaveID
		}
		if sorted[i].Region != sorted[j].Region {
			return sorted[i].Region < sorted[j].Region
		}
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].Line < sorted[j].Line
	})

	var diags []ImportRowDiagnostic
	for i := 0; i < len(sorted); i++ {
		a := sorted[i]
		aEnd := uint64(a.Start) + uint64(a.Span)
		for j := i + 1; j < len(sorted); j++ {
			b := sorted[j]
			if b.SlaveID != a.SlaveID || b.Region != a.Region {
				break
			}
			if uint64(b.Start) >= aEnd {
				break
			}
			first, second := a, b
			if first.Line > second.Line {
				first, second = b, a
			}
			secondEnd := uint64(second.Start) + uint64(second.Span)
			diags = append(diags, ImportRowDiagnostic{
				Line:        second.Line,
				Name:        second.Name,
				Address:     fmt.Sprintf("%d", second.Start),
				Severity:    ImportSeverityWarning,
				Field:       "address",
				Message:     fmt.Sprintf("寄存器区间 [%d,%d) 与第 %d 行(%s)重叠", second.Start, secondEnd, first.Line, first.Name),
				OverlapLine: first.Line,
			})
		}
	}

	sort.Slice(diags, func(i, j int) bool {
		if diags[i].Line != diags[j].Line {
			return diags[i].Line < diags[j].Line
		}
		return diags[i].OverlapLine < diags[j].OverlapLine
	})

	return diags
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

// escapeCSVFormula neutralizes spreadsheet formula prefixes while keeping plain decimals numeric.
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

// FormatImportDiagnosticsCSV exports line-level diagnostics as UTF-8 BOM CSV
// so it opens cleanly in Excel on Windows.
func FormatImportDiagnosticsCSV(diags []ImportRowDiagnostic) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"行号", "点位名称", "原始地址", "级别", "字段", "原因"}); err != nil {
		return nil, err
	}
	for _, d := range diags {
		row := []string{
			fmt.Sprintf("%d", d.Line),
			escapeCSVFormula(d.Name),
			escapeCSVFormula(d.Address),
			escapeCSVFormula(d.Severity),
			escapeCSVFormula(d.Field),
			escapeCSVFormula(d.Message),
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
