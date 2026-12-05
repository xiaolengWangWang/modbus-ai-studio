package trend

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"strings"
	"time"
)

func safeCSV(s string) string {
	if strings.HasPrefix(strings.TrimLeft(s, " \t\r\n"), "=") || strings.HasPrefix(strings.TrimLeft(s, " \t\r\n"), "+") || strings.HasPrefix(strings.TrimLeft(s, " \t\r\n"), "-") || strings.HasPrefix(strings.TrimLeft(s, " \t\r\n"), "@") || strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\r") {
		return "'"+s
	}
	return s
}

func (d Document) rows() [][]string {
	head := []string{"timestamp (RFC3339)"}
	for _, series := range d.Series {
		label := series.Label
		if series.Unit != "" {
			label += " ("+series.Unit+")"
		}
		head = append(head, label)
	}
	rows := [][]string{head}
	for _, sample := range d.Samples {
		rows = append(rows, append([]string{sample.Time.Format(time.RFC3339Nano)}, sample.Values...))
	}
	return rows
}

func (d Document) Export(format string) ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	switch format {
	case "json":
		return json.MarshalIndent(d, "", "  ")
	case "csv":
		var b bytes.Buffer
		b.WriteString("\xef\xbb\xbf")
		w := csv.NewWriter(&b)
		rows := d.rows()
		for i, value := range rows[0] {
			rows[0][i] = safeCSV(value)
		}
		if err := w.WriteAll(rows); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	case "xlsx":
		return d.xlsx()
	default:
		return nil, fmt.Errorf("不支持的趋势导出格式 %q", format)
	}
}

// A minimal, standards-based XLSX workbook with inline strings. Numeric values
// longer than 15 characters are kept as text to avoid Excel precision loss.
func (d Document) xlsx() ([]byte, error) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	files := []struct{name, body string}{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Trend" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
	}
	for _, file := range files {
		w, err := z.Create(file.name)
		if err != nil { return nil, err }
		if _, err = w.Write([]byte(file.body)); err != nil { return nil, err }
	}
	var sheet bytes.Buffer
	sheet.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for r, row := range d.rows() {
		fmt.Fprintf(&sheet, "<row r=\"%d\">", r+1)
		for c, value := range row {
			if value == "" { continue }
			ref := fmt.Sprintf("%c%d", 'A'+c, r+1)
			if _, ok := Number(value); r > 0 && c > 0 && ok && len(value) <= 15 {
				fmt.Fprintf(&sheet, "<c r=\"%s\"><v>%s</v></c>", ref, value)
			} else {
				fmt.Fprintf(&sheet, "<c r=\"%s\" t=\"inlineStr\"><is><t xml:space=\"preserve\">", ref)
				if err := xml.EscapeText(&sheet, []byte(value)); err != nil { return nil, err }
				sheet.WriteString("</t></is></c>")
			}
		}
		sheet.WriteString("</row>")
	}
	sheet.WriteString("</sheetData></worksheet>")
	w, err := z.Create("xl/worksheets/sheet1.xml")
	if err != nil { return nil, err }
	if _, err = w.Write(sheet.Bytes()); err != nil { return nil, err }
	if err = z.Close(); err != nil { return nil, err }
	return b.Bytes(), nil
}
