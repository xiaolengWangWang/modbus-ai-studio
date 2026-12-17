package ui

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
)

func (ws *Workspace) bindFaultLog(l *faultLog, in *inspector, parent fyne.Window) {
	l.onSelect = in.showLog
	l.onClear = func() {
		if in.event != nil {
			in.clear()
		}
	}
	l.onExport = func(es []logEntry) {
		ws.fileTask(parent, "导出日志", "正在整理筛选结果", func(ctx context.Context) (func(), error) {
			data, err := faultLogCSV(ctx, es)
			if err != nil {
				return nil, err
			}
			return func() {
				ws.saveDiagnosticFileTo(parent, fmt.Sprintf("日志-%s.csv", time.Now().Format("20060102-150405")), data)
			}, nil
		})
	}
}

// Responses and connection descriptions may include text from external devices.
func logCSVText(s string) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) > 0 && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + s
	}
	return s
}

func faultLogCSV(ctx context.Context, es []logEntry) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"时间", "级别", "事件", "窗口", "摘要", "分析", "发送 HEX", "接收 HEX"}); err != nil {
		return nil, err
	}
	for _, e := range es {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		level, _ := e.severity()
		window := ""
		if e.Window > 0 {
			window = strconv.Itoa(e.Window)
		}
		if err := w.Write([]string{e.Time.Format("2006-01-02 15:04:05.000"), level, logCSVText(e.kindLabel()), window, logCSVText(e.Detail), logCSVText(e.Analysis), hexs(e.TX), hexs(e.RX)}); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}
