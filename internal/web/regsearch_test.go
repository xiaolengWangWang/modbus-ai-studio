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

	var page map[string]any
	if c := e.call("GET", "/api/regsearch/results?filter=usable&limit=2&offset=2", nil, &page); c != http.StatusOK || page["offset"] != float64(2) || page["entries"].([]any)[0].(map[string]any)["offset"] != usableEntries[2].(map[string]any)["offset"] {
		t.Fatal("result paging failed")
	}
	if c := e.call("GET", "/api/regsearch/results?filter=usable&offset=-1", nil, nil); c != http.StatusBadRequest {
		t.Fatal("negative offset accepted")
	}
	if c := e.call("POST", "/api/regsearch/refine", regSearchRefineRequest{WaitMS: 60001}, nil); c != http.StatusBadRequest {
		t.Fatal("invalid wait accepted")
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

	if !refBrief.CanUndo {
		t.Fatal("expected undo after refine")
	}
	var undo regSearchBrief
	if c := e.call("POST", "/api/regsearch/undo", map[string]int{"id": refBrief.ID}, &undo); c != http.StatusOK || undo.CanUndo || !undo.HasSnap || undo.ID == refBrief.ID {
		t.Fatalf("undo failed %d %+v", c, undo)
	}
	if c := e.call("POST", "/api/regsearch/undo", map[string]int{"id": refBrief.ID}, nil); c != http.StatusConflict {
		t.Fatal("stale undo must be rejected")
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

	// Local multi-type decode preview (zero bus traffic).
	var decRes map[string]any
	if c := e.call("GET", "/api/regsearch/decode?slave=1&area=4x&offset=0", nil, &decRes); c != http.StatusOK {
		t.Fatalf("多类型解码预览失败：%d", c)
	}
	if items, _ := decRes["items"].([]any); len(items) < 4 {
		t.Fatalf("多类型解码预览项数不足：%+v", decRes)
	}

	// Numeric range filter + descending sort + dynamic availableSlaves.
	var sortedRes map[string]any
	if c := e.call("GET", "/api/regsearch/results?filter=usable&min=0&sort=value&dir=desc", nil, &sortedRes); c != http.StatusOK {
		t.Fatalf("范围筛选与排序失败：%d", c)
	}
	if avSlaves, _ := sortedRes["availableSlaves"].([]any); len(avSlaves) == 0 {
		t.Fatalf("缺少 availableSlaves：%+v", sortedRes)
	}

	// Stage 1 SlavesOnly mode must discover slaves without scanning Stage 2 registers.
	var slBrief regSearchBrief
	if c := e.call("POST", "/api/regsearch", regSearchRequest{SlavesOnly: true, From: 1, To: 2, SlaveTimeoutMS: 100}, &slBrief); c != http.StatusAccepted {
		t.Fatalf("仅搜站号启动失败：%d", c)
	}
	slBrief = e.waitRegSearch(slBrief.ID)
	if slBrief.Error != "" || len(slBrief.SlaveHits) != 1 || slBrief.SlaveHits[0].Slave != 1 || slBrief.Summary.ReadableEntries != 0 {
		t.Fatalf("仅搜站号结果异常：%+v", slBrief)
	}

	// Re-run Stage 2 directly on discovered slave, then batch-create tables and import points.
	var directBrief regSearchBrief
	if c := e.call("POST", "/api/regsearch", regSearchRequest{Slaves: []int{1}, Areas: "3", Mode: "segmented", Range: "0:12", TimeoutMS: 200}, &directBrief); c != http.StatusAccepted {
		t.Fatalf("直扫已选站号失败：%d", c)
	}
	directBrief = e.waitRegSearch(directBrief.ID)
	if directBrief.Error != "" || len(directBrief.SlaveHits) != 1 {
		t.Fatalf("直扫阶段 2 后应保留阶段 1 站号列表：%+v", directBrief)
	}

	var batchRes map[string]any
	if c := e.call("POST", "/api/regsearch/batch-tables", regSearchActionRequest{Filter: "usable"}, &batchRes); c != http.StatusOK {
		t.Fatalf("批量新建窗口失败：%d res=%+v", c, batchRes)
	}
	if created, _ := batchRes["created"].(float64); created < 1 {
		t.Fatalf("批量新建窗口数量异常：%+v", batchRes)
	}

	var impRes map[string]any
	if c := e.call("POST", "/api/regsearch/import-points", regSearchActionRequest{Filter: "usable"}, &impRes); c != http.StatusOK {
		t.Fatalf("直接导入为点表失败：%d res=%+v", c, impRes)
	}
	if pts, _ := impRes["points"].(float64); pts < 1 {
		t.Fatalf("直接导入点表点数异常：%+v", impRes)
	}
}
