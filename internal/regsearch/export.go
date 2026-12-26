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

// SaveSnapshot encodes snap to JSON (bounded by MaxSnapshotBytes) and writes it with mode 0600.
func SaveSnapshot(path string, snap Snapshot) error {
	if snap.Version == 0 {
		snap.Version = SnapshotVersion
	}
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if len(b) > MaxSnapshotBytes {
		return fmt.Errorf("搜索快照超过 %d 字节上限", MaxSnapshotBytes)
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
			if c.BatchOnly && c.Zero {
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
			if e.BatchOnly && e.Zero {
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
