package ai

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDebugLoopAndRedaction(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "debug-secret") {
			t.Error("secret exposed")
		}
		if n.Add(1) == 1 {
			fmt.Fprint(w, envelope(`{"tool":"read","slave":1,"offset":0,"count":1}`))
			return
		}
		if !strings.Contains(string(b), "T1") {
			t.Error("missing tool evidence")
		}
		fmt.Fprint(w, envelope(strings.ReplaceAll(goodResult, "E1", "T1")))
	}))
	defer srv.Close()
	c := Client{Endpoint: srv.URL, Key: "debug-secret", Model: DefaultModel}
	r, s, err := c.Debug(context.Background(), fixture, "test", func(ctx context.Context, a ToolCall) (any, error) { return "debug-secret", nil })
	if err != nil || len(s.Evidence) != 2 || r.Usage.TotalTokens != 92 || n.Load() != 2 {
		t.Fatalf("%v %+v", err, r)
	}
}
func TestDebugRejectsUntrustedActions(t *testing.T) {
	for _, bad := range []string{`{"tool":"write","slave":1,"offset":0,"count":1}`, `{"tool":"apply","value":22}`, `{"tool":"read","slave":0,"offset":0,"count":1}`, `{"tool":"probe","slave":1,"offset":65535,"count":2}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, envelope(bad)) }))
		c := Client{Endpoint: srv.URL, Key: "abc", Model: DefaultModel}
		_, _, err := c.Debug(context.Background(), fixture, "test", func(ctx context.Context, a ToolCall) (any, error) { t.Fatal("unexpected execution"); return nil, nil })
		srv.Close()
		if err == nil {
			t.Fatal(bad)
		}
	}
}

func TestDebugFormatRetry(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		success     bool
	}{
		{"report", goodResult, true},
		{"broken twice", "{", false},
		{"write after malformed", `{"tool":"apply"}`, false},
		{"panel after malformed", `{"tool":"panel","panel":"历史报文"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch n.Add(1) {
				case 1:
					fmt.Fprint(w, envelope(`{"tool":"read","slave":1,"offset":0,"count":1}`))
				case 2:
					fmt.Fprint(w, envelope("{"))
				default:
					b, _ := io.ReadAll(r.Body)
					if !strings.Contains(string(b), "T1") || !strings.Contains(string(b), "上一轮输出格式错误") {
						t.Error("missing recovery context")
					}
					fmt.Fprint(w, envelope(tc.reply))
				}
			}))
			defer srv.Close()
			c := Client{Endpoint: srv.URL, Key: "test-secret", Model: DefaultModel}
			calls := 0
			out, _, err := c.Debug(context.Background(), fixture, "test", func(ctx context.Context, a ToolCall) (any, error) {
				calls++
				if a.Tool != "read" {
					t.Fatalf("unexpected %v", a)
				}
				return "ok", nil
			})
			if (err == nil) != tc.success || calls != 1 || n.Load() != 3 || out.UsageKnown {
				t.Fatal(err, calls, n.Load(), out.UsageKnown)
			}
		})
	}
}

// A model that returns a final report at its second turn must already have
// received the locally completed read-only chain, including its evidence IDs.
func TestDebugCompletesSearchBeforeNextTurn(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			fmt.Fprint(w, envelope(`{"tool":"stations","offset":0,"count":1}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "T3") {
			t.Error("model saw an incomplete chain")
		}
		fmt.Fprint(w, envelope(strings.ReplaceAll(goodResult, "E1", "T3")))
	}))
	defer srv.Close()
	c := Client{Endpoint: srv.URL, Key: "test-secret", Model: DefaultModel}
	s := Snapshot{ID: "debug-example", Evidence: []Evidence{{ID: "E1", Kind: "debug_scope", Data: []byte(`{"scope":{"from_slave":1,"to_slave":3,"first_offset":0,"last_offset":31,"allow_values":true}}`)}}}
	var calls []string
	_, s, err := c.Debug(context.Background(), s, "站号未知，搜索偏移0到31，现场值65.3，容差0.01。", func(_ context.Context, a ToolCall) (any, error) {
		calls = append(calls, a.Tool)
		switch a.Tool {
		case "stations":
			return map[string]any{"answered": []map[string]any{{"slave": 1, "normal": true}}, "remaining_requests": 93}, nil
		case "search":
			return map[string]int{"readable": 32, "remaining_requests": 92}, nil
		case "find":
			return map[string]int{"distinct_addresses": 1}, nil
		}
		t.Fatal("unexpected request", a)
		return nil, nil
	})
	if err != nil || n.Load() != 2 || len(s.Evidence) != 4 || strings.Join(calls, ",") != "stations,search,find" {
		t.Fatal(err, n.Load(), calls)
	}
}
