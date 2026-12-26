package update

import (
 "context"
 "net/http"
 "net/http/httptest"
 "os"
 "path/filepath"
 "strconv"
 "strings"
 "testing"
)

func TestAuditDownloadRejectsOversizeAndPreservesUnrelatedFiles(t *testing.T) {
 dir := t.TempDir()
 keep := filepath.Join(dir, "user-backup")
 if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil { t.Fatal(err) }
 sum := strings.Repeat("ab", 32)
 if _, err := Download(context.Background(), Asset{Name:"x.zip", Size:maxUpdateDownloadBytes+1}, sum, dir, nil); err == nil { t.Fatal("oversized release metadata accepted") }
 if _, err := Download(context.Background(), Asset{Name:"x.zip"}, "invalid", dir, nil); err == nil { t.Fatal("invalid checksum accepted") }
 server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
  w.Header().Set("Content-Length", strconv.FormatInt(maxUpdateDownloadBytes+1,10))
  w.WriteHeader(http.StatusOK)
 }))
 defer server.Close()
 useSources(t, Source{Name: "test", LatestURL: server.URL})
 if _, err := Download(context.Background(), Asset{Name:"x.zip", URL:server.URL}, sum, dir, nil); err == nil { t.Fatal("oversized response accepted") }
 if b, err := os.ReadFile(keep); err != nil || string(b)!="keep" { t.Fatalf("unrelated file modified: %v",err) }
 if _, err := os.Stat(filepath.Join(dir,"x.zip")); !os.IsNotExist(err) { t.Fatalf("unexpected final package: %v",err) }
}
