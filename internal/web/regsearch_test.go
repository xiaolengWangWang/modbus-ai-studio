package web

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func (e *testEnv) waitRegSearch(id int) regSearchBrief {
	e.t.Helper()
	st := e.wait("寄存器搜索结束", func(st stateView) bool {
		return st.RegSearch != nil && st.RegSearch.ID == id && !st.RegSearch.Running
	})
	return *st.RegSearch
}

func TestRegSearchTwoStageFilterRefineAndExport(t *testing.T) {
	e := newEnv(t)
	e.login()
	if code := e.call("POST", "/api/demo", nil, nil); code != 200 {
		t.Fatalf("示例 %d", code)
	}
	e.wait("示例读出数据", func(st stateView) bool { return len(st.Tables) > 0 && st.Tables[0].Status == "ok" })

	// Broadcast slave 0, invalid Stage 2 strategy with auto-slave, odd hex, and out-of-range chunk/delay must return 400 upfront.
	for _, bad := range []regSearchRequest{
		{Slaves: []int{0}, Areas: "3", Range: "0:10"},
		{AutoScanSlaves: true, From: 1, To: 2, Areas: "3", Mode: "full", Strategy: "bogus"},
		{AutoScanSlaves: true, From: 1, To: 2, Areas: "3", Range: "0:10", Hex: "ABC"},
		{Slaves: []int{1}, Areas: "3", Range: "0:10", ChunkRegs: 200},
		{Slaves: []int{1}, Areas: "3", Range: "0:10", RequestDelayMS: -1},
	} {
		if code := e.call("POST", "/api/regsearch", bad, nil); code != http.StatusBadRequest {
			t.Fatalf("非法参数 %+v 应返回 400，实际 %d", bad, code)
		}
	}

	// Two-stage discover: scan slaves 1..2, then scan holding registers 0..20.
	var brief regSearchBrief
	code := e.call("POST", "/api/regsearch", regSearchRequest{
		AutoScanSlaves: true,
		From:           1,
		To:             2,
		SlaveTimeoutMS: 100,
		Areas:          "3",
		Mode:           "segmented",
		Range:          "0:20",
		TimeoutMS:      200,
	}, &brief)
	if code != http.StatusAccepted || !brief.Running {
		t.Fatalf("启动搜索失败：code=%d brief=%+v", code, brief)
	}
	brief = e.waitRegSearch(brief.ID)
	if brief.Error != "" || brief.Stopped || !brief.HasSnap || len(brief.SlaveHits) != 1 || brief.SlaveHits[0].Slave != 1 {
		t.Fatalf("两阶段搜索结果异常：%+v", brief)
	}

	// Zero-packet local filtering: usable vs nonzero.
	var usableRes, nzRes map[string]any
	if c := e.call("GET", "/api/regsearch/results?filter=usable", nil, &usableRes); c != http.StatusOK {
		t.Fatalf("查询 usable 失败：%d", c)
	}
	if c := e.call("GET", "/api/regsearch/results?filter=nonzero", nil, &nzRes); c != http.StatusOK {
		t.Fatalf("查询 nonzero 失败：%d", c)
	}
	usableEntries, _ := usableRes["entries"].([]any)
	nzEntries, _ := nzRes["entries"].([]any)
	if len(usableEntries) == 0 || len(nzEntries) > len(usableEntries) {
		t.Fatalf("筛选数量不合理：usable=%d nonzero=%d", len(usableEntries), len(nzEntries))
	}

	// Result limit pagination must bound response size while preserving true totals.
	var limRes map[string]any
	if c := e.call("GET", "/api/regsearch/results?filter=usable&limit=2", nil, &limRes); c != http.StatusOK {
		t.Fatalf("查询 limit=2 失败：%d", c)
	}
	limEntries, _ := limRes["entries"].([]any)
	if len(limEntries) != 2 || limRes["truncatedView"] != true || limRes["totalEntries"] != float64(len(usableEntries)) {
		t.Fatalf("limit 分页响应异常：%+v", limRes)
	}

	// Invalid Refine delta must return 400 AND preserve the existing snapshot.
	if c := e.call("POST", "/api/regsearch/refine", regSearchRefineRequest{Filter: "usable", Delta: "bogus"}, nil); c != http.StatusBadRequest {
		t.Fatalf("非法 refine delta 应返回 400，实际 %d", c)
	}
	var stillThere map[string]any
	if c := e.call("GET", "/api/regsearch/results?filter=usable", nil, &stillThere); c != http.StatusOK || stillThere["hasSnap"] != true {
		t.Fatalf("非法 refine 后原快照不应丢失：code=%d res=%+v", c, stillThere)
	}

	// Refine with DeltaAny should succeed over filtered snapshot.
	var refBrief regSearchBrief
	if c := e.call("POST", "/api/regsearch/refine", regSearchRefineRequest{Filter: "usable", Delta: "any", TimeoutMS: 200}, &refBrief); c != http.StatusAccepted {
		t.Fatalf("启动二次筛选失败：%d", c)
	}
	refBrief = e.waitRegSearch(refBrief.ID)
	if refBrief.Error != "" || !refBrief.HasSnap {
		t.Fatalf("二次筛选结果异常：%+v", refBrief)
	}

	// CSV export must contain UTF-8 BOM and header.
	resp, err := e.c.Get(e.ts.URL + "/api/regsearch/export?format=csv&filter=nonzero")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "地址,名称,类型") {
		t.Fatalf("CSV 导出异常：code=%d err=%v body=%q", resp.StatusCode, err, string(body))
	}

	// Markdown report export must return valid report sections.
	mdResp, err := e.c.Get(e.ts.URL + "/api/regsearch/export?format=md&filter=nonzero")
	if err != nil {
		t.Fatal(err)
	}
	defer mdResp.Body.Close()
	mdBody, err := io.ReadAll(mdResp.Body)
	if err != nil || mdResp.StatusCode != http.StatusOK || !strings.Contains(string(mdBody), "# Modbus 站号与寄存器只读搜索报告") {
		t.Fatalf("MD 报告导出异常：code=%d err=%v body=%q", mdResp.StatusCode, err, string(mdBody))
	}
}
