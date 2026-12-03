package ui

import (
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"modbus-ai-studio/internal/appstore"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLitePreferencesMigrationAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	s, err := appstore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a := test.NewApp()
	defer a.Quit()
	a.Preferences().SetString("old", "legacy")
	p := &sqlitePrefs{s: s, old: a.Preferences()}
	if got := p.IntWithFallback("missing", 4); got != 4 {
		t.Fatal(got)
	}
	if got := p.IntWithFallback("missing", 9); got != 9 {
		t.Fatalf("missing fallback frozen: %d", got)
	}
	if got := p.String("old"); got != "legacy" {
		t.Fatal(got)
	}
	p.SetString("old", "new")
	p.RemoveValue("gone")
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = appstore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p = &sqlitePrefs{s: s, old: a.Preferences()}
	if got := p.String("old"); got != "new" {
		t.Fatal(got)
	}
	if got := p.StringWithFallback("gone", "fallback"); got != "fallback" {
		t.Fatal(got)
	}
}
func TestSnapshotReadFailureBlocksWritesUntilRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshots.db")
	s, err := appstore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a := test.NewTempApp(t)
	ws := openWS(t, a, false)
	var expected []byte
	locked(func() { ws.setNetworkTarget("example.invalid:502"); expected, err = ws.encodeWorkspace() })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Append("workspace", expected); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { locked(func() { SetAppStore(nil); s.Close() }) })
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	locked(func() {
		SetAppStore(s)
		if err := ws.restoreLatestSnapshot(); err == nil || !snapshotsBlocked.Load() || ws.snapshotError == "" {
			t.Fatalf("failure did not freeze snapshots: %v", err)
		}
	})
	s, err = appstore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	locked(func() {
		appStore = s
		ws.setNetworkTarget("new.invalid:502")
		ws.saveSnapshot()
	})
	entries, err := s.List("workspace", 10)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != string(expected) {
		t.Fatalf("failed recovery wrote snapshot: entries=%d err=%v", len(entries), err)
	}
	locked(func() {
		if err := ws.restoreLatestSnapshot(); err != nil || snapshotsBlocked.Load() {
			t.Fatalf("retry: %v", err)
		}
		if ws.networkTarget() != "example.invalid:502" {
			t.Fatal("retry did not restore original")
		}
	})
}
func TestStoredResultsOnlyRestoresWorkspace(t *testing.T) {
	s, err := appstore.Open(filepath.Join(t.TempDir(), "results.db"))
	if err != nil {
		t.Fatal(err)
	}
	locked(func() { SetAppStore(s) })
	t.Cleanup(func() { locked(func() { SetAppStore(nil); s.Close() }) })
	a := test.NewTempApp(t)
	ws := openWS(t, a, false)
	var data []byte
	locked(func() {
		ws.setNetworkTarget("restored.invalid:502")
		data, err = ws.encodeWorkspace()
		ws.setNetworkTarget("original.invalid:502")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Append("probe_report", data); err != nil {
		t.Fatal(err)
	}
	if err = s.Append("workspace", data); err != nil {
		t.Fatal(err)
	}
	locked(func() {
		ws.openStoredResults()
		popup := ws.win.Canvas().Overlays().Top()
		var sel *widget.Select
		for _, o := range pickerObjects(popup) {
			if v, ok := o.(*widget.Select); ok && len(v.Options) > 1 {
				sel = v
				break
			}
		}
		if sel == nil {
			t.Fatal("results selector missing")
		}
		var probe, workspace string
		for _, v := range sel.Options {
			if strings.HasPrefix(v, "寄存器检测") {
				probe = v
			}
			if strings.HasPrefix(v, "工作区快照") {
				workspace = v
			}
		}
		btn := findButtons(popup, "恢复选中的工作区")[0]
		sel.SetSelected(probe)
		btn.OnTapped()
		if ws.networkTarget() != "original.invalid:502" {
			t.Fatal("probe result changed workspace")
		}
		sel.SetSelected(workspace)
		btn.OnTapped()
		if ws.networkTarget() != "restored.invalid:502" {
			t.Fatal("workspace not restored")
		}
	})
}
