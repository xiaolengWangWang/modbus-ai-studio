package points

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ProbeRegisterSample represents a single register/coil result collected by register probing.
type ProbeRegisterSample struct {
	SlaveID      uint8
	FunctionCode uint8
	Offset       uint16
	Readable     bool
	RawValue     uint16
	HasValue     bool
}

// ProbeToDraftOptions controls filtering and formatting when converting probe results into point drafts.
type ProbeToDraftOptions struct {
	OnlyNonZero      bool
	UseRangeFilter   bool
	MinOffset        uint16
	MaxOffset        uint16
	UseManualAddress bool
	NamePrefix       string
}

// ToPointDrafts converts readable register probe samples into normalized ImportPointDraft rows,
// supporting non-zero filtering, offset range filtering, and manual/zero-based address formatting.
func ToPointDrafts(samples []ProbeRegisterSample, opts ProbeToDraftOptions) []ImportPointDraft {
	filtered := make([]ProbeRegisterSample, 0, len(samples))
	for _, s := range samples {
		if !s.Readable {
			continue
		}
		if opts.OnlyNonZero && (!s.HasValue || s.RawValue == 0) {
			continue
		}
		if opts.UseRangeFilter && (s.Offset < opts.MinOffset || s.Offset > opts.MaxOffset) {
			continue
		}
		filtered = append(filtered, s)
	}
	if len(filtered) == 0 {
		return nil
	}

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].SlaveID != filtered[j].SlaveID {
			return filtered[i].SlaveID < filtered[j].SlaveID
		}
		if filtered[i].FunctionCode != filtered[j].FunctionCode {
			return filtered[i].FunctionCode < filtered[j].FunctionCode
		}
		return filtered[i].Offset < filtered[j].Offset
	})

	drafts := make([]ImportPointDraft, 0, len(filtered))
	for i, s := range filtered {
		region, dataType, access, _ := probeFunctionDefaults(s.FunctionCode)
		name, addr := ProbeDraftIdentity(s, opts)
		draft := InferPointDefaults(ImportPointDraft{
			Line:     i + 2, // 1-based CSV row index after header
			SlaveID:  s.SlaveID,
			Region:   region,
			Name:     name,
			Address:  addr,
			DataType: dataType,
			Access:   access,
		})
		drafts = append(drafts, draft)
	}
	return drafts
}

// FormatStandardTemplateCSV exports point drafts as a UTF-8 BOM CSV template that opens cleanly
// in Excel on Windows. When drafts is empty, built-in example rows are included.
func FormatStandardTemplateCSV(drafts []ImportPointDraft) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(&buf)
	header := []string{"点位名称", "从站ID", "寄存器区", "寄存器地址", "数据类型", "字节序", "倍率", "单位", "读写权限", "备注"}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	if len(drafts) == 0 {
		examples := [][]string{
			{"一网供水温度", "1", "holding", "40001", "FLOAT32", "ABCD", "1", "℃", "RO", "示例：32位浮点只读"},
			{"阀门开度设定", "1", "holding", "40003", "UINT16", "", "0.1", "%", "RW", "示例：16位无符号可写"},
			{"循环泵运行状态", "1", "coil", "00001", "BOOL", "", "1", "", "RW", "示例：线圈开关量"},
		}
		for _, row := range examples {
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}
	} else {
		for _, d := range drafts {
			scaleStr := "1"
			if d.HasScale {
				scaleStr = strconv.FormatFloat(d.Scale, 'f', -1, 64)
			}
			slaveStr := ""
			if d.SlaveID > 0 {
				slaveStr = strconv.Itoa(int(d.SlaveID))
			}
			note := d.Note
			if note == "" {
				note = "自动生成，建议核对类型/字节序与单位"
			}
			row := []string{
				escapeCSVFormula(d.Name),
				slaveStr,
				escapeCSVFormula(d.Region),
				escapeCSVFormula(d.Address),
				escapeCSVFormula(d.DataType),
				escapeCSVFormula(d.Endian),
				scaleStr,
				escapeCSVFormula(d.Unit),
				escapeCSVFormula(d.Access),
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

func probeFunctionDefaults(fc uint8) (region, dataType, access, prefix string) {
	switch fc {
	case 1:
		return "coil", "BOOL", "RW", "Coil"
	case 2:
		return "discrete", "BOOL", "RO", "DI"
	case 3:
		return "holding", "UINT16", "RW", "HR"
	case 4:
		return "input", "UINT16", "RO", "IR"
	default:
		return "holding", "UINT16", "RO", "Reg"
	}
}

func formatProbeManualAddress(fc uint8, offset uint16) string {
	n := int(offset) + 1
	switch fc {
	case 1:
		if offset < 9999 {
			return fmt.Sprintf("%05d", n)
		}
		return fmt.Sprintf("%06d", n)
	case 2:
		if offset < 9999 {
			return strconv.Itoa(10000 + n)
		}
		return strconv.Itoa(100000 + n)
	case 3:
		if offset < 9999 {
			return strconv.Itoa(40000 + n)
		}
		return strconv.Itoa(400000 + n)
	case 4:
		if offset < 9999 {
			return strconv.Itoa(30000 + n)
		}
		return strconv.Itoa(300000 + n)
	default:
		return strconv.Itoa(int(offset))
	}
}

// ProbeDraftIdentity uses identical names and address widths for the preview and CSV.
func ProbeDraftIdentity(s ProbeRegisterSample, opts ProbeToDraftOptions) (string, string) {
	_, _, _, defaultPrefix := probeFunctionDefaults(s.FunctionCode)
	prefix := strings.TrimSpace(opts.NamePrefix)
	if prefix == "" {
		prefix = defaultPrefix
	}

	addr := strconv.Itoa(int(s.Offset))
	if opts.UseManualAddress {
		addr = formatProbeManualAddress(s.FunctionCode, s.Offset)
	}

	return fmt.Sprintf("%s_%04d", prefix, s.Offset), addr
}
