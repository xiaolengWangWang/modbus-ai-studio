package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestListModelsUsesOnlyCredentialsAndReturnsModelIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/models" || r.Header.Get("Authorization") != "Bearer test-key" || err != nil || len(body) != 0 {
			t.Error("unexpected model discovery request")
		}
		io.WriteString(w, `{"data":[{"id":"model-current","name":"Current"},{"id":"model-current"},{"id":" "},{"id":"new-model"}]}`)
	}))
	defer server.Close()

	c := Client{Endpoint: server.URL, Key: "test-key"}
	got, err := c.ListModels(context.Background())
	if err != nil || !slices.Equal(got, []Model{{ID: "model-current"}, {ID: "new-model"}}) {
		t.Fatalf("got %+v, error %v", got, err)
	}
}

func TestListModelsRejectsRedirectAndHidesServerErrorBody(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("model discovery followed a redirect")
	}))
	defer destination.Close()
	for _, status := range []int{http.StatusFound, http.StatusUnauthorized, http.StatusTooManyRequests} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", destination.URL)
			w.WriteHeader(status)
			io.WriteString(w, "test-key")
		}))
		c := Client{Endpoint: server.URL, Key: "test-key"}
		_, err := c.ListModels(context.Background())
		server.Close()
		if err == nil || strings.Contains(err.Error(), "test-key") {
			t.Errorf("status %d returned unsafe or missing error", status)
		}
	}
}
