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
