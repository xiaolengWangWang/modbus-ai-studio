package diag

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"time"
)

// ChecklistSample is a cached reading. Checklist has no transport or device handle.
type ChecklistSample struct {
	Window    string
	Point     SnapshotItem
	LastOK    time.Time
	Scan      time.Duration
	HasLimits bool
	Low, High float64
	Enum      map[int]string
	Unchanged bool // equal readings from distinct successful polls
}

type ChecklistRow struct {
	Window         string
	Key            PointKey
	LastOK         time.Time
	Value, Unit    string
	Status, Reason string
}

type ChecklistReport struct {
	GeneratedAt            time.Time
	Scope, Status          string
	Passed, Review, Failed int
	Rows                   []ChecklistRow
	PayloadSHA256          string
	Options                ChecklistOptions
}

type ChecklistOptions struct{ WarnZero, WarnUnchanged bool }

const (
	checklistPass   = "通过"
	checklistReview = "预警"
	checklistFail   = "失败"
)

// EvaluateChecklist compares engineering values only when the cached read is valid.
// Configured write limits are advisory, never a process alarm threshold.
func EvaluateChecklist(now time.Time, scope string, samples []ChecklistSample, options ChecklistOptions) ChecklistReport {
	r := ChecklistReport{GeneratedAt: now.UTC(), Scope: scope}
	r.Options = options
	for _, sample := range samples {
		row := inspectSample(now, sample, options)
		switch row.Status {
		case checklistPass:
			r.Passed++
		case checklistReview:
			r.Review++
		case checklistFail:
			r.Failed++
		}
		r.Rows = append(r.Rows, row)
	}
	switch {
	case len(r.Rows) == 0:
		r.Status = "无样本"
	case r.Failed > 0:
		r.Status = checklistFail
	case r.Review > 0:
		r.Status = checklistReview
	default:
		r.Status = checklistPass
	}
	r.PayloadSHA256 = r.fingerprint()
	return r
}

// Hash the structured payload independently of the selected presentation.
// Compare against a separately retained digest. This is not a signature.
func (r ChecklistReport) fingerprint() string {
	r.PayloadSHA256 = ""
	// All report fields are primitive values or UTC timestamps.
	data, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func (r ChecklistReport) Valid() bool {
	return r.PayloadSHA256 != "" && r.PayloadSHA256 == r.fingerprint()
}

func inspectSample(now time.Time, s ChecklistSample, options ChecklistOptions) ChecklistRow {
	p := s.Point
	row := ChecklistRow{Window: s.Window, Key: p.Key, LastOK: s.LastOK.UTC(), Unit: p.Unit, Status: checklistFail}
	maxAge := 10 * time.Second
	if s.Scan > math.MaxInt64/3 {
		maxAge = time.Duration(math.MaxInt64)
	} else if d := 3 * s.Scan; d > maxAge {
		maxAge = d
	}
	switch {
	case p.Quality != "" && p.Quality != "ok":
		row.Reason = p.Quality
	case s.LastOK.IsZero():
		row.Reason = "尚无成功采样"
	case s.LastOK.After(now):
		row.Reason = "采样时间晚于点检时间"
	case now.Sub(s.LastOK) > maxAge:
		row.Reason = fmt.Sprintf("缓存超过 %s", maxAge)
	case p.HasNumeric && (math.IsNaN(p.NumericValue) || math.IsInf(p.NumericValue, 0)):
		row.Reason = "数值无效"
	case !p.HasNumeric && p.ScaledText == "" && len(p.RawRegs) == 0:
		row.Reason = "缺少读数"
	default:
		row.Value = p.ScaledText
		row.Status = checklistPass
		var warnings []string
		if p.HasNumeric {
			v := p.NumericValue
			if row.Value == "" {
				row.Value = strconv.FormatFloat(v, 'g', -1, 64)
			}
			if s.HasLimits && (v < s.Low || v > s.High) {
				warnings = append(warnings, fmt.Sprintf("超出配置的写入范围 [%g, %g]，请核对量程", s.Low, s.High))
			}
			if len(s.Enum) > 0 {
				if _, ok := s.Enum[int(v)]; !ok || float64(int(v)) != v {
					warnings = append(warnings, "枚举未定义")
				}
			}
			if options.WarnZero && v == 0 {
				dt := strings.ToUpper(strings.TrimSpace(p.DataType))
				_, hasZeroEnum := s.Enum[0]
				if dt != "BOOL" && dt != "BIT" && !hasZeroEnum {
					warnings = append(warnings, "零值")
				}
			}
		}
		if options.WarnUnchanged && s.Unchanged {
			warnings = append(warnings, "两次采样值相同，请核对是否为死值")
		}
		if len(warnings) > 0 {
			row.Status = checklistReview
			row.Reason = strings.Join(warnings, "，")
		}
	}
	return row
}

func (r ChecklistReport) Summary() string {
	return fmt.Sprintf("%s · 共 %d 项，%d 通过，%d 预警，%d 失败", r.Status, len(r.Rows), r.Passed, r.Review, r.Failed)
}

func (row ChecklistRow) Text() string {
	stamp := "无"
	if !row.LastOK.IsZero() {
		stamp = row.LastOK.Format(time.RFC3339)
	}
	value := row.Value
	if row.Status == checklistFail {
		value = "—"
	} else {
		value += row.Unit
	}
	return strings.Join(strings.Fields(fmt.Sprintf("[%s] %s · 站号 %d %s +%d %s · %s · 最近成功 %s %s", row.Status, row.Window, row.Key.SlaveID, row.Key.Area, row.Key.Offset, row.Key.Name, value, stamp, row.Reason)), " ")
}

// Use indented code blocks so device strings cannot create Markdown links or images.
func (r ChecklistReport) Markdown() string {
	var out strings.Builder
	scope := strings.Join(strings.Fields(r.Scope), " ")
	fmt.Fprintf(&out, "# 只读现场点检\n\n%s\n\n    %s\n\n%s\n\n", r.GeneratedAt.Format(time.RFC3339), scope, r.Summary())
	out.WriteString("基于已有轮询缓存，地址从 0 开始。超过 3 个轮询周期且超过 10 秒的读数失效。写入范围仅作复核参考。\n\n")
	fmt.Fprintf(&out, "数据指纹 SHA-256 · %s\n\n零值预警 %t · 死值预警 %t\n", r.PayloadSHA256, r.Options.WarnZero, r.Options.WarnUnchanged)
	out.WriteString("\n## 点位明细\n\n")
	for _, row := range r.Rows {
		fmt.Fprintf(&out, "    %s\n", row.Text())
	}
	return out.String()
}

func (r ChecklistReport) HTML() string {
	var out strings.Builder
	out.WriteString(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>只读现场点检</title>
<style>body{font:16px sans-serif;max-width:76em;margin:2em auto;color:#183048}table{border-collapse:collapse;width:100%}td,th{padding:.6em;text-align:left;border-bottom:1px solid #ccd6dd}th{background:#edf4fa}tr[data-state="失败"]{color:#962721}tr[data-state="预警"]{color:#805000}td,code{overflow-wrap:anywhere}@media print{tr{break-inside:avoid}}</style>
<body><h1>只读现场点检</h1>`)
	esc := html.EscapeString
	fmt.Fprintf(&out, "<p>%s · %s</p><h2>%s</h2><p>地址从 0 开始。超过 3 个轮询周期且超过 10 秒的缓存失效。写入范围仅作复核参考。</p>", r.GeneratedAt.Format(time.RFC3339), esc(r.Scope), esc(r.Summary()))
	fmt.Fprintf(&out, "<p>零值预警 %t · 死值预警 %t</p>", r.Options.WarnZero, r.Options.WarnUnchanged)
	out.WriteString("<table><thead><tr><th>状态</th><th>窗口</th><th>站号 / 区域 / 偏移</th><th>点名</th><th>读数</th><th>最近成功</th><th>说明</th></tr></thead><tbody>")
	for _, row := range r.Rows {
		stamp := "—"
		if !row.LastOK.IsZero() {
			stamp = row.LastOK.Format(time.RFC3339)
		}
		value := row.Value + row.Unit
		if row.Status == checklistFail {
			value = "—"
		}
		fmt.Fprintf(&out, `<tr data-state="%s"><td>%s</td><td>%s</td><td>%d / %s / %d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`, esc(row.Status), esc(row.Status), esc(row.Window), row.Key.SlaveID, esc(row.Key.Area), row.Key.Offset, esc(row.Key.Name), esc(value), stamp, esc(row.Reason))
	}
	fmt.Fprintf(&out, "</tbody></table><p>数据指纹 SHA-256 · <code>%s</code></p></body></html>", esc(r.PayloadSHA256))
	return out.String()
}

// CSV emits a UTF-8 BOM and neutralizes spreadsheet formulas in device text.
func (r ChecklistReport) CSV() []byte {
	var b strings.Builder
	b.WriteString("\uFEFF")
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	w.Write([]string{"点检时间", "范围", "窗口", "站号", "区域", "偏移(0起始)", "点名", "值", "单位", "最近成功", "状态", "原因", "PayloadSHA256"})
	for _, row := range r.Rows {
		stamp := ""
		if !row.LastOK.IsZero() {
			stamp = row.LastOK.Format(time.RFC3339Nano)
		}
		fields := []string{r.GeneratedAt.Format(time.RFC3339Nano), r.Scope, row.Window, strconv.Itoa(int(row.Key.SlaveID)), row.Key.Area, strconv.Itoa(int(row.Key.Offset)), row.Key.Name, row.Value, row.Unit, stamp, row.Status, row.Reason, r.PayloadSHA256}
		for i, f := range fields {
			if len(f) > 0 && (f[0] == '\t' || f[0] == '\r') {
				fields[i] = "'" + f
				continue
			}
			if t := strings.TrimSpace(f); len(t) > 0 && strings.ContainsAny(t[:1], "=+-@") {
				if v, err := strconv.ParseFloat(t, 64); err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
					fields[i] = "'" + f
				}
			}
		}
		w.Write(fields)
	}
	w.Flush()
	return []byte(b.String())
}
