package points

import (
	"fmt"
	"strings"
	"unicode"
)

// ImportFieldSlot represents a canonical column slot in a point table.
type ImportFieldSlot string

const (
	SlotName    ImportFieldSlot = "name"
	SlotAddress ImportFieldSlot = "address"
	SlotType    ImportFieldSlot = "type"
	SlotEndian  ImportFieldSlot = "endian"
	SlotScale   ImportFieldSlot = "scale"
	SlotUnit    ImportFieldSlot = "unit"
	SlotAccess  ImportFieldSlot = "access"
	SlotMin     ImportFieldSlot = "min"
	SlotMax     ImportFieldSlot = "max"
	SlotEnum    ImportFieldSlot = "enum"
)

// ImportStrategy controls how validated incoming points are applied to the workspace.
type ImportStrategy string

const (
	ImportStrategyAppend    ImportStrategy = "append"
	ImportStrategyReplace   ImportStrategy = "replace"
	ImportStrategyNewWindow ImportStrategy = "new_window"
)

// HeaderMappingResult holds auto-detected and manually overridden column bindings.
type HeaderMappingResult struct {
	ColumnIndex     map[ImportFieldSlot]int
	MissingRequired []ImportFieldSlot
	AmbiguousSlots  map[ImportFieldSlot][]int
	UnmappedHeaders []string
}

// ImportPointDraft is a normalized point representation used for P1 default inference
// and transactional strategy application.
type ImportPointDraft struct {
	Line           int
	SlaveID        uint8
	Region         string
	Name           string
	Address        string
	DataType       string
	Endian         string
	Scale          float64
	HasScale       bool
	Unit           string
	Access         string
	Note           string
	InferredFields []ImportFieldSlot
}

// ImportApplyResult summarizes the outcome of applying an import strategy without mutating inputs.
type ImportApplyResult struct {
	Points          []ImportPointDraft
	Added           int
	Replaced        int
	Kept            int
	CreateNewWindow bool
}

var p1RequiredSlots = []ImportFieldSlot{
	SlotName,
	SlotAddress,
	SlotType,
}

var p1HeaderAliases = map[ImportFieldSlot][]string{
	SlotName: {
		"name", "tag", "tagname", "pointname", "signal", "label",
		"名称", "点名", "点位名称", "点名称", "变量名", "测点名称", "属性名称",
	},
	SlotAddress: {
		"address", "addr", "offset", "regaddr", "register", "registeraddress", "modbusaddress",
		"地址", "寄存器地址", "寄存器", "偏移", "偏移量", "地址偏移", "起始地址", "点位地址",
	},
	SlotType: {
		"type", "datatype", "valuetype", "format",
		"类型", "数据类型", "值类型", "寄存器类型",
	},
	SlotEndian: {
		"endian", "byteorder", "wordorder", "order",
		"字节序", "大小端", "高低字序", "字序",
	},
	SlotScale: {
		"scale", "factor", "ratio", "multiplier", "gain",
		"倍率", "变比", "系数", "比例系数", "缩放系数",
	},
	SlotUnit: {
		"unit", "units", "uom",
		"单位", "工程单位",
	},
	SlotAccess: {
		"access", "rw", "permission", "mode", "writable",
		"读写", "读写权限", "权限", "可写",
	},
	SlotMin: {
		"min", "minvalue", "rangemin", "lowlimit",
		"最小值", "下限", "量程下限",
	},
	SlotMax: {
		"max", "maxvalue", "rangemax", "highlimit",
		"最大值", "上限", "量程上限",
	},
	SlotEnum: {
		"enum", "enummap", "mapping", "states",
		"枚举", "枚举值", "状态映射", "字典",
	},
}

// stripParenthesizedNotes removes trailing/inline parenthesized notes such as "(必填)" or "（中文）".
func stripParenthesizedNotes(raw string) string {
	var b strings.Builder
	depth := 0
	for _, r := range raw {
		switch r {
		case '(', '（', '[', '【':
			depth++
			continue
		case ')', '）', ']', '】':
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NormalizeHeaderToken normalizes header strings for alias lookup:
// converts full-width ASCII to half-width, lowercases, and strips separators/punctuation.
func NormalizeHeaderToken(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		// Full-width ASCII variants (0xFF01..0xFF5E) -> half-width (0x21..0x7E)
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if r == 0x3000 || unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '_', '-', '/', '\\', '(', ')', '（', '）', '[', ']', '【', '】', ':', '：', '.':
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// ResolveHeaderColumns maps raw CSV/XLSX headers onto canonical ImportFieldSlot values,
// supporting multi-language aliases, parenthesized header notes, and manual column index overrides.
func ResolveHeaderColumns(headers []string, manualOverrides map[ImportFieldSlot]int) HeaderMappingResult {
	aliasIndex := make(map[string]ImportFieldSlot, 64)
	for slot, aliases := range p1HeaderAliases {
		for _, a := range aliases {
			aliasIndex[NormalizeHeaderToken(a)] = slot
		}
	}

	res := HeaderMappingResult{
		ColumnIndex:    make(map[ImportFieldSlot]int),
		AmbiguousSlots: make(map[ImportFieldSlot][]int),
	}

	slotHits := make(map[ImportFieldSlot][]int)

	for idx, h := range headers {
		norm := NormalizeHeaderToken(h)
		if norm == "" {
			continue
		}
		slot, ok := aliasIndex[norm]
		if !ok {
			baseNorm := NormalizeHeaderToken(stripParenthesizedNotes(h))
			if baseNorm != "" {
				slot, ok = aliasIndex[baseNorm]
			}
		}
		if ok {
			slotHits[slot] = append(slotHits[slot], idx)
		} else {
			res.UnmappedHeaders = append(res.UnmappedHeaders, strings.TrimSpace(h))
		}
	}

	for slot, cols := range slotHits {
		res.ColumnIndex[slot] = cols[0]
		if len(cols) > 1 {
			res.AmbiguousSlots[slot] = cols
		}
	}

	for slot, colIdx := range manualOverrides {
		if colIdx >= 0 && colIdx < len(headers) {
			res.ColumnIndex[slot] = colIdx
			delete(res.AmbiguousSlots, slot)
		}
	}

	for _, req := range p1RequiredSlots {
		if _, ok := res.ColumnIndex[req]; !ok {
			res.MissingRequired = append(res.MissingRequired, req)
		}
	}

	return res
}

// InferPointDefaults fills sensible defaults for omitted optional fields (endian, scale, access)
// and records which fields were inferred so the preview UI can highlight them.
func InferPointDefaults(in ImportPointDraft) ImportPointDraft {
	out := in
	out.InferredFields = nil

	if !out.HasScale || out.Scale == 0 {
		out.Scale = 1
		out.HasScale = true
		out.InferredFields = append(out.InferredFields, SlotScale)
	}

	span := RegisterSpanForDataType(out.DataType, 0)
	if span >= 2 && strings.TrimSpace(out.Endian) == "" {
		out.Endian = "ABCD"
		out.InferredFields = append(out.InferredFields, SlotEndian)
	}

	normAccess := normalizeAccessMode(out.Access)
	if normAccess == "" {
		out.Access = "RO"
		out.InferredFields = append(out.InferredFields, SlotAccess)
	} else {
		out.Access = normAccess
	}

	return out
}

func normalizeAccessMode(raw string) string {
	switch NormalizeHeaderToken(raw) {
	case "":
		return ""
	case "rw", "readwrite", "w", "write", "读写", "可写":
		return "RW"
	case "ro", "readonly", "r", "read", "只读":
		return "RO"
	default:
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

func pointIdentityKey(p ImportPointDraft) string {
	if name := strings.ToLower(strings.TrimSpace(p.Name)); name != "" {
		return "name:" + name
	}
	return fmt.Sprintf("addr:%d:%s:%s", p.SlaveID, strings.ToLower(strings.TrimSpace(p.Region)), strings.TrimSpace(p.Address))
}

// ApplyImportStrategy builds a new point draft slice according to the chosen
// import strategy without mutating existing or incoming slices.
// Note: this operates on draft previews (Append concatenates rows; Replace
// merges by identity key). For workspace Table commits, use MergeTableWithStrategy.
func ApplyImportStrategy(existing []ImportPointDraft, incoming []ImportPointDraft, strategy ImportStrategy) (ImportApplyResult, error) {
	switch strategy {
	case ImportStrategyNewWindow:
		out := make([]ImportPointDraft, len(incoming))
		copy(out, incoming)
		return ImportApplyResult{
			Points:          out,
			Added:           len(out),
			Kept:            len(existing),
			CreateNewWindow: true,
		}, nil

	case ImportStrategyAppend:
		out := make([]ImportPointDraft, 0, len(existing)+len(incoming))
		out = append(out, existing...)
		out = append(out, incoming...)
		return ImportApplyResult{
			Points: out,
			Added:  len(incoming),
			Kept:   len(existing),
		}, nil

	case ImportStrategyReplace:
		out := make([]ImportPointDraft, len(existing))
		copy(out, existing)
		indexByKey := make(map[string]int, len(out))
		for i, p := range out {
			indexByKey[pointIdentityKey(p)] = i
		}
		replacedExisting := make(map[int]struct{})
		var added, replaced int
		for _, inc := range incoming {
			key := pointIdentityKey(inc)
			if idx, ok := indexByKey[key]; ok {
				out[idx] = inc
				replaced++
				if idx < len(existing) {
					replacedExisting[idx] = struct{}{}
				}
			} else {
				indexByKey[key] = len(out)
				out = append(out, inc)
				added++
			}
		}
		return ImportApplyResult{
			Points:   out,
			Added:    added,
			Replaced: replaced,
			Kept:     len(existing) - len(replacedExisting),
		}, nil

	default:
		return ImportApplyResult{}, fmt.Errorf("不支持的导入策略: %s", strategy)
	}
}

// TableMergeStats summarizes how incoming points were merged into a workspace Table.
type TableMergeStats struct {
	Added           int
	Replaced        int
	Kept            int
	CreateNewWindow bool
}

// MergeTableWithStrategy builds a new point Table according to the chosen ImportStrategy
// without mutating the existing Table, validating bounds, multi-register overlaps,
// and bit-vs-register exclusivity via Table.Add.
//   - ImportStrategyReplace: replaces the entire table with incoming points (default desktop behavior).
//   - ImportStrategyAppend: keeps all existing points and merges incoming points (same key updates in place).
//   - ImportStrategyNewWindow: returns a fresh table with only incoming points and sets CreateNewWindow=true.
func MergeTableWithStrategy(existing Table, incoming []Point, strategy ImportStrategy) (Table, TableMergeStats, error) {
	switch strategy {
	case ImportStrategyReplace:
		out := make(Table, len(incoming))
		for _, p := range incoming {
			if err := p.Normalize(); err != nil {
				return nil, TableMergeStats{}, err
			}
			if err := out.Add(p); err != nil {
				return nil, TableMergeStats{}, err
			}
		}
		replaced := 0
		for k := range out {
			if _, ok := existing[k]; ok {
				replaced++
			}
		}
		return out, TableMergeStats{
			Added:    len(out),
			Replaced: replaced,
			Kept:     0,
		}, nil

	case ImportStrategyAppend:
		out := make(Table, len(existing)+len(incoming))
		for k, p := range existing {
			out[k] = p
		}
		seenIncoming := make(map[Key]struct{}, len(incoming))
		var added, replaced int
		for _, p := range incoming {
			if err := p.Normalize(); err != nil {
				return nil, TableMergeStats{}, err
			}
			k := p.Key()
			if _, existed := out[k]; existed {
				delete(out, k)
			}
			if err := out.Add(p); err != nil {
				return nil, TableMergeStats{}, err
			}
			if _, dup := seenIncoming[k]; dup {
				continue
			}
			seenIncoming[k] = struct{}{}
			if _, existed := existing[k]; existed {
				replaced++
			} else {
				added++
			}
		}
		return out, TableMergeStats{
			Added:    added,
			Replaced: replaced,
			Kept:     len(existing) - replaced,
		}, nil

	case ImportStrategyNewWindow:
		out := make(Table, len(incoming))
		for _, p := range incoming {
			if err := p.Normalize(); err != nil {
				return nil, TableMergeStats{}, err
			}
			if err := out.Add(p); err != nil {
				return nil, TableMergeStats{}, err
			}
		}
		return out, TableMergeStats{
			Added:           len(out),
			Kept:            len(existing),
			CreateNewWindow: true,
		}, nil

	default:
		return nil, TableMergeStats{}, fmt.Errorf("不支持的导入策略: %s", strategy)
	}
}
