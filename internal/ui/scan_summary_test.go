package ui

import (
	"strings"
	"testing"

	"modbus-ai-studio/internal/slavescan"
)

func TestSlaveScanSummaryDistinguishesIncomplete(t *testing.T) {
	result := slavescan.Result{Hits: []slavescan.Hit{{ID: 1}}, NoResponse: []int{2}, Inconclusive: []int{3}, Completed: 3, Canceled: true}
	text := slaveScanSummary(result, 1, 5)
	for _, want := range []string{"已完成 3 / 5", "发现 1 个站号", "正常响应 1", "未响应 1", "无法判断 1", "未响应站号：2", "无法判断站号：3", "尚有站号未完成扫描，不计入未响应"} {
		if !strings.Contains(text, want) {
			t.Errorf("结果缺少 %q：%s", want, text)
		}
	}
}
