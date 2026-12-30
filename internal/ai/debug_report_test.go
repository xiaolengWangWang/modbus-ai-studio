package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDebugFactsUseLocalEvidence(t *testing.T) {
	s := Snapshot{ID: "debug", Evidence: []Evidence{{ID: "T1", Kind: "diagnostic_tool", Data: []byte(`{"request":{"tool":"read","slave":1,"offset":11,"count":1},"result":{"words":[653]}}`)}}}
	wrong := Claim{Text: "站号 9 的 40099 是唯一地址", EvidenceIDs: []string{"T1"}}
	model := Result{Summary: wrong.Text, Observations: []Claim{wrong}, Hypotheses: []Claim{wrong, {Text: "可能存在反馈延迟"}}, NextChecks: []string{"复核 40099", "等待反馈稳定后复测"}}
	out, err := localDebugResult(s, model)
	if err != nil || strings.Contains(out.Markdown(), "40099") || !strings.Contains(out.Markdown(), "站号 1 · 偏移 11 · 数量 1 · 原始值 [653]") || len(out.Hypotheses) != 1 || len(out.NextChecks) != 1 {
		t.Fatal(out, err)
	}
	model.Summary = "写入已成功"
	if _, err = localDebugResult(s, model); err == nil {
		t.Fatal("read accepted as control")
	}
	s.Evidence = append(s.Evidence, Evidence{ID: "T2", Kind: "diagnostic_tool", Data: []byte(`{"request":{"tool":"apply"},"result":{"result":"FAIL","readbacks":3}}`)})
	if _, err = localDebugResult(s, model); err == nil {
		t.Fatal("failed control reported as success")
	}
	s.Evidence[1].Data = []byte(`{"request":{"tool":"apply"},"result":{"result":"PASS","readbacks":3}}`)
	out, err = localDebugResult(s, model)
	if err != nil || !strings.Contains(out.Summary, "PASS") || strings.Contains(out.Markdown(), "40099") {
		t.Fatal(out, err)
	}
}
func TestReanalysisRejectsFalseControlClaim(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, envelope(`{"summary":"写入成功","observations":[],"hypotheses":[],"next_checks":[]}`))
	}))
	defer srv.Close()
	c := Client{Endpoint: srv.URL, Key: "fake-review-key", Model: DefaultModel}
	_, err := c.Analyze(context.Background(), Snapshot{ID: "debug", Evidence: []Evidence{{ID: "E1", Kind: "debug_scope", Data: []byte("{}")}}}, "复查")
	if err == nil || !strings.Contains(err.Error(), "PASS") {
		t.Fatal(err)
	}
}
