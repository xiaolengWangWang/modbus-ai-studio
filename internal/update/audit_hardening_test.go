package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// H1: Authoritative primary source cannot be overridden by a non-authoritative mirror advertising a higher version.
func TestAuditLatestAuthoritativeBeatsHigherMirrorVersion(t *testing.T) {
	fastRetry(t)
	serve := func(tag string, url string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(Release{Tag: tag, Assets: []Asset{{Name: "p.zip", URL: url}}})
		}))
	}
	primary := serve("v3.2.2", "https://github.com/a/p.zip")
	mirror := serve("v9.9.9", "https://gitee.com/a/p.zip")
	defer primary.Close()
	defer mirror.Close()

	useSources(t,
		Source{Name: "GitHub", LatestURL: primary.URL, PageURL: "https://github.com/r", Authoritative: true},
		Source{Name: "Gitee", LatestURL: mirror.URL, PageURL: "https://gitee.com/r", Authoritative: false},
	)
	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest failed: %v", err)
	}
	if rel.Source != "GitHub" || rel.Version() != "3.2.2" {
		t.Fatalf("expected authoritative GitHub 3.2.2, got %s %s", rel.Source, rel.Version())
	}
	if len(rel.Assets[0].Mirrors) != 0 {
		t.Fatalf("mismatched mirror version should not attach as mirror: %+v", rel.Assets[0].Mirrors)
	}

	// When authoritative source fails completely, fallback mirror is still allowed.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusForbidden)
	}))
	defer down.Close()
	useSources(t,
		Source{Name: "GitHub", LatestURL: down.URL, Authoritative: true},
		Source{Name: "Gitee", LatestURL: mirror.URL, Authoritative: false},
	)
	rel, err = Latest(context.Background())
	if err != nil || rel.Source != "Gitee" || rel.Version() != "9.9.9" {
		t.Fatalf("expected fallback to Gitee when GitHub fails, got %+v err=%v", rel, err)
	}
}

// H2: Mirror fallback still runs when primary returns 403/404, and 429 is retried.
func TestAuditDownloadFallsBackOn403AndRetries429(t *testing.T) {
	fastRetry(t)
	data := []byte(strings.Repeat("mirror-ok", 1024))
	sum := sha256.Sum256(data)

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer primary.Close()

	var mirrorHits atomic.Int32
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mirrorHits.Add(1) == 1 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		w.Write(data)
	}))
	defer mirror.Close()

	useSources(t,
		Source{Name: "primary", LatestURL: primary.URL},
		Source{Name: "mirror", LatestURL: mirror.URL},
	)
	a := Asset{Name: "p.zip", URL: primary.URL, Mirrors: []string{mirror.URL}, Size: int64(len(data))}
	gotPath, err := Download(context.Background(), a, hex.EncodeToString(sum[:]), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("expected fallback mirror after 403 and 429 retry to succeed, got: %v", err)
	}
	if b, _ := os.ReadFile(gotPath); string(b) != string(data) {
		t.Fatalf("downloaded content mismatch")
	}
	if mirrorHits.Load() < 2 {
		t.Fatalf("expected 429 retry on mirror, got %d hits", mirrorHits.Load())
	}
}

// H3: Checksum parses ## SHA-256 section and rejects conflicting hashes for the same filename.
func TestAuditChecksumRejectsConflictAndUsesSHA256Section(t *testing.T) {
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("b", 64)
	r := Release{Body: fmt.Sprintf("## Notes\n%s  pkg.zip\n\n## SHA-256\n%s  pkg.zip\n", h1, h2)}
	got, ok := r.Checksum("pkg.zip")
	if !ok || got != h2 {
		t.Fatalf("expected SHA-256 section hash %s, got %q ok=%v", h2, got, ok)
	}

	conflict := Release{Body: fmt.Sprintf("## SHA-256\n%s  pkg.zip\n%s  pkg.zip\n", h1, h2)}
	if _, ok := conflict.Checksum("pkg.zip"); ok {
		t.Fatal("expected conflicting checksums for same asset to be rejected")
	}
	if _, ok := conflict.Checksum(""); ok {
		t.Fatal("expected empty filename to be rejected")
	}
}

// M1: Resuming with unknown Asset.Size populates total from Content-Range, and a completed .part is reused without hitting network.
func TestAuditDownload206TotalAndCompletedPartReuse(t *testing.T) {
	fastRetry(t)
	data := []byte(strings.Repeat("0123456789abcdef", 1024))
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])

	// 1. Pre-populate complete .part -> must promote directly without sending any HTTP request.
	dir1 := t.TempDir()
	part1 := filepath.Join(dir1, "p.zip.part")
	if err := os.WriteFile(part1, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		start := 0
		if rg := r.Header.Get("Range"); rg != "" {
			fmt.Sscanf(rg, "bytes=%d-", &start)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)-start))
			w.WriteHeader(http.StatusPartialContent)
			w.Write(data[start:])
			return
		}
		w.Write(data)
	}))
	defer srv.Close()
	useSources(t, Source{Name: "test", LatestURL: srv.URL})

	if _, err := Download(context.Background(), Asset{Name: "p.zip", URL: srv.URL}, sumHex, dir1, nil); err != nil {
		t.Fatalf("completed .part reuse failed: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 network requests for complete valid .part, got %d", hits.Load())
	}

	// 2. Partial .part with Asset.Size == 0 -> Content-Range total must populate progress total.
	dir2 := t.TempDir()
	half := len(data) / 2
	if err := os.WriteFile(filepath.Join(dir2, "p.zip.part"), data[:half], 0o600); err != nil {
		t.Fatal(err)
	}
	var seenTotal int64
	if _, err := Download(context.Background(), Asset{Name: "p.zip", URL: srv.URL, Size: 0}, sumHex, dir2, func(done, total int64) {
		if total > 0 {
			seenTotal = total
		}
	}); err != nil {
		t.Fatalf("206 resume with unknown Asset.Size failed: %v", err)
	}
	if seenTotal != int64(len(data)) {
		t.Fatalf("expected Content-Range total %d, got %d", len(data), seenTotal)
	}
}

// M3: Production allowlist rejects non-443 ports on allowlisted hosts.
func TestAuditAllowedUpdateURLRejectsCustomPort(t *testing.T) {
	if err := allowedUpdateURL("https://github.com/a/b"); err != nil {
		t.Fatalf("expected standard HTTPS github.com allowed: %v", err)
	}
	if err := allowedUpdateURL("https://github.com:443/a/b"); err != nil {
		t.Fatalf("expected explicit :443 allowed: %v", err)
	}
	if err := allowedUpdateURL("https://github.com:8443/a/b"); err == nil {
		t.Fatal("expected non-443 port on allowlisted host to be rejected")
	}
}
