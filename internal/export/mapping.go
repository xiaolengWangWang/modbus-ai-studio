package export

import (
	"encoding/csv"
	"strings"
)

// FieldMapping ties a source point, including its bit index, to the actual
// field name emitted by the selected renderer after collision handling.
type FieldMapping struct {
	Address string
	Name    string
	Field   string
}

func (r Result) MappingCSV() []byte {
	if r.Blocked() || len(r.Mapping) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("\uFEFF")
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	w.Write([]string{"源地址", "原点名", "导出字段"})
	for _, m := range r.Mapping {
		row := []string{m.Address, m.Name, m.Field}
		for i, s := range row {
			if formula(s) {
				row[i] = "'" + s
			}
		}
		w.Write(row)
	}
	w.Flush()
	return []byte(b.String())
}
