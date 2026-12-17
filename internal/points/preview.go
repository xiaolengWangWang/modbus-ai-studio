package points

import (
	"context"
	"fmt"
	"strings"
)

// ParseCSVPreview retains the physical row numbers and uses the same validation
// as Parse. Only the desktop preview opts into header aliases and overrides.
func ParseCSVPreview(ctx context.Context, data []byte, opts CSVDecodeOptions, progress func(float64)) (Import, CSVDecodeResult, error) {
	if err := ctx.Err(); err != nil {
		return Import{}, CSVDecodeResult{}, err
	}
	meta, err := DecodeCSVBytes(data, opts)
	if err != nil {
		return Import{}, meta, err
	}
	rows, lines, err := readDelimited(ctx, strings.NewReader(meta.Text), meta.Separator)
	meta.Text = ""
	if err != nil {
		return Import{}, meta, err
	}
	station := ""
	if len(rows) > 0 && !isAttrTable(rows[0]) {
		h := rows[0]
		if col, ok := columns(h)["从站ID"]; ok {
			for n, row := range rows[1:] {
				if col >= len(row) {
					continue
				}
				id := strings.TrimSpace(row[col])
				if id == "" {
					continue
				}
				if station != "" && id != station {
					return Import{}, meta, fmt.Errorf("第 %d 行：包含不同从站，请按从站拆分点表", lines[n+1])
				}
				station = id
			}
		}
		mapping := ResolveHeaderColumns(h, nil)
		names := map[ImportFieldSlot]string{SlotName: "名称", SlotAddress: "地址", SlotType: "类型", SlotEndian: "字节序", SlotScale: "倍率", SlotUnit: "单位", SlotAccess: "读写", SlotMin: "最小", SlotMax: "最大", SlotEnum: "枚举"}
		for slot, i := range mapping.ColumnIndex {
			label := names[slot]
			if len(mapping.AmbiguousSlots[slot]) > 0 || (hasColumns(h, label) && strings.TrimSpace(h[i]) != label) {
				return Import{}, meta, fmt.Errorf("多列匹配“%s”，请保留一列", label)
			}
			if slot == SlotAddress {
				switch NormalizeHeaderToken(stripParenthesizedNotes(h[i])) {
				case "offset", "偏移", "偏移量", "地址偏移":
					return Import{}, meta, fmt.Errorf("偏移量缺少数据区，请改用完整地址，如 40001")
				}
			}
			h[i] = label
		}
	}
	report := func(f float64) {
		if progress != nil {
			progress(f)
		}
	}
	report(0.3)
	imp, err := parseRows(ctx, rows, lines, stage{report, 0.3, 1})
	if err == nil && len(imp.Points) == 0 {
		err = fmt.Errorf("没有可导入的点位")
	}
	if station != "" {
		imp.Notes = append(imp.Notes, fmt.Sprintf("文件从站 ID 为 %s。导入不会修改站号，请核对读取窗口的站号。", station))
	}
	return imp, meta, err
}
