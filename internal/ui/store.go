package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"io"
	"log"
	"modbus-ai-studio/internal/appstore"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
)

var appStore *appstore.Store
var preferenceError atomic.Value
var snapshotsBlocked atomic.Bool

func reportPreferenceError(err error) {
	if err != nil {
		preferenceError.Store(err.Error())
	}
}
func preferenceErrorText() string {
	if v := preferenceError.Load(); v != nil {
		return v.(string)
	}
	return ""
}

func SetAppStore(s *appstore.Store) { appStore = s; snapshotsBlocked.Store(false) }

type wrappedApp struct {
	fyne.App
	prefs fyne.Preferences
}

func (a *wrappedApp) Preferences() fyne.Preferences { return a.prefs }

type wrappedDesktop struct {
	*wrappedApp
	desktop.App
}

// WrapApp redirects Fyne preferences to SQLite while preserving desktop tray support.
func WrapApp(a fyne.App) fyne.App {
	if appStore == nil {
		return a
	}
	w := &wrappedApp{App: a, prefs: &sqlitePrefs{s: appStore, old: a.Preferences()}}
	if d, ok := a.(desktop.App); ok {
		return &wrappedDesktop{w, d}
	}
	return w
}

type sqlitePrefs struct {
	s         *appstore.Store
	old       fyne.Preferences
	mu        sync.Mutex
	listeners []func()
}

func (p *sqlitePrefs) read(k string, v any, legacy func() (any, bool)) {
	b, err := p.s.Get("pref/" + k)
	if errors.Is(err, appstore.ErrNotFound) {
		old, exists := legacy()
		if !exists {
			return
		}
		b, err = json.Marshal(old)
		if err == nil {
			var inserted bool
			inserted, err = p.s.PutIfAbsent("pref/"+k, b)
			if err == nil && !inserted {
				b, err = p.s.Get("pref/" + k)
			}
		}
	}
	if err != nil {
		log.Printf("SQLite 偏好读取/迁移失败 (%s): %v", k, err)
		reportPreferenceError(err)
		return
	}
	if string(b) != "null" {
		if err = json.Unmarshal(b, v); err != nil {
			log.Printf("SQLite 偏好格式错误 (%s): %v", k, err)
		}
	}
}
func (p *sqlitePrefs) write(k string, v any) {
	b, e := json.Marshal(v)
	if e == nil {
		e = p.s.Put("pref/"+k, b)
	}
	if e != nil {
		log.Printf("SQLite 偏好保存失败 (%s): %v", k, e)
		reportPreferenceError(e)
		return
	}
	for _, f := range p.ChangeListeners() {
		f()
	}
}
func (p *sqlitePrefs) RemoveValue(k string) { p.write(k, nil) }
func (p *sqlitePrefs) AddChangeListener(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listeners = append(p.listeners, f)
}
func (p *sqlitePrefs) ChangeListeners() []func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]func(){}, p.listeners...)
}
func (p *sqlitePrefs) Bool(k string) bool { return p.BoolWithFallback(k, false) }
func (p *sqlitePrefs) BoolWithFallback(k string, fallback bool) bool {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.BoolWithFallback(k, false)
		b := p.old.BoolWithFallback(k, true)
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetBool(k string, v bool) { p.write(k, v) }
func (p *sqlitePrefs) BoolList(k string) []bool { return p.BoolListWithFallback(k, nil) }
func (p *sqlitePrefs) BoolListWithFallback(k string, fallback []bool) []bool {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.BoolListWithFallback(k, []bool{true})
		b := p.old.BoolListWithFallback(k, []bool{false})
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetBoolList(k string, v []bool) { p.write(k, v) }
func (p *sqlitePrefs) Float(k string) float64         { return p.FloatWithFallback(k, 0) }
func (p *sqlitePrefs) FloatWithFallback(k string, fallback float64) float64 {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.FloatWithFallback(k, 1234567)
		b := p.old.FloatWithFallback(k, -1234567)
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetFloat(k string, v float64) { p.write(k, v) }
func (p *sqlitePrefs) FloatList(k string) []float64 { return p.FloatListWithFallback(k, nil) }
func (p *sqlitePrefs) FloatListWithFallback(k string, fallback []float64) []float64 {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.FloatListWithFallback(k, []float64{1234567})
		b := p.old.FloatListWithFallback(k, []float64{-1234567})
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetFloatList(k string, v []float64) { p.write(k, v) }
func (p *sqlitePrefs) Int(k string) int                   { return p.IntWithFallback(k, 0) }
func (p *sqlitePrefs) IntWithFallback(k string, fallback int) int {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.IntWithFallback(k, 1234567)
		b := p.old.IntWithFallback(k, -1234567)
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetInt(k string, v int) { p.write(k, v) }
func (p *sqlitePrefs) IntList(k string) []int { return p.IntListWithFallback(k, nil) }
func (p *sqlitePrefs) IntListWithFallback(k string, fallback []int) []int {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.IntListWithFallback(k, []int{1234567})
		b := p.old.IntListWithFallback(k, []int{-1234567})
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetIntList(k string, v []int) { p.write(k, v) }
func (p *sqlitePrefs) String(k string) string       { return p.StringWithFallback(k, "") }
func (p *sqlitePrefs) StringWithFallback(k string, fallback string) string {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.StringWithFallback(k, "sentinel-a")
		b := p.old.StringWithFallback(k, "sentinel-b")
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetString(k string, v string) { p.write(k, v) }
func (p *sqlitePrefs) StringList(k string) []string { return p.StringListWithFallback(k, nil) }
func (p *sqlitePrefs) StringListWithFallback(k string, fallback []string) []string {
	v := fallback
	p.read(k, &v, func() (any, bool) {
		a := p.old.StringListWithFallback(k, []string{"sentinel-a"})
		b := p.old.StringListWithFallback(k, []string{"sentinel-b"})
		return a, reflect.DeepEqual(a, b)
	})
	return v
}
func (p *sqlitePrefs) SetStringList(k string, v []string) { p.write(k, v) }

func (ws *Workspace) openStoredResults() {
	if appStore == nil {
		dialog.ShowInformation("保存的结果", "数据库不可用", ws.win)
		return
	}
	kinds := []string{"probe_report", "ai_report", "workspace"}
	names := []string{"寄存器检测", "AI 诊断", "工作区快照"}
	var labels []string
	var bodies []string
	var resultKinds []string
	for i, k := range kinds {
		entries, err := appStore.List(k, 200)
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		for _, e := range entries {
			labels = append(labels, fmt.Sprintf("%s · %s · #%d", names[i], e.CreatedAt.Local().Format("2006-01-02 15:04:05"), e.ID))
			bodies = append(bodies, string(e.Data))
			resultKinds = append(resultKinds, k)
		}
	}
	logs, err := appStore.List("log", 10000)
	if err != nil {
		dialog.ShowError(err, ws.win)
		return
	}
	var text strings.Builder
	for i := len(logs) - 1; i >= 0; i-- {
		fmt.Fprintf(&text, "%s %s", logs[i].CreatedAt.Local().Format("2006-01-02 15:04:05"), logs[i].Data)
		if !strings.HasSuffix(string(logs[i].Data), "\n") {
			text.WriteByte('\n')
		}
	}
	labels = append(labels, "运行日志（最近 10000 条）")
	bodies = append(bodies, text.String())
	resultKinds = append(resultKinds, "log")
	content := widget.NewMultiLineEntry()
	content.Wrapping = fyne.TextWrapWord
	content.Disable()
	selectResult := widget.NewSelect(labels, func(v string) {
		for i, label := range labels {
			if label == v {
				content.SetText(bodies[i])
				return
			}
		}
	})
	selectResult.PlaceHolder = "选择结果"
	restore := widget.NewButton("恢复选中的工作区", func() {
		for i, label := range labels {
			if label == selectResult.Selected && len(bodies) > i && resultKinds[i] == "workspace" {
				if err := ws.applyWorkspace([]byte(bodies[i])); err != nil {
					dialog.ShowError(err, ws.win)
				}
				return
			}
		}
	})
	copyResult := widget.NewButton("复制内容", func() { ws.app.Clipboard().SetContent(content.Text) })
	export := widget.NewButton("导出文本…", func() {
		d := dialog.NewFileSave(func(w fyne.URIWriteCloser, err error) {
			if err != nil {
				dialog.ShowError(err, ws.win)
				return
			}
			if w == nil {
				return
			}
			_, err = io.WriteString(w, content.Text)
			closeErr := w.Close()
			if err == nil {
				err = closeErr
			}
			if err != nil {
				dialog.ShowError(err, ws.win)
			}
		}, ws.win)
		d.SetFileName("ModbusAIStudio-日志.txt")
		d.Show()
	})
	dlg := dialog.NewCustom("保存的结果", "关闭", container.NewBorder(selectResult, container.NewHBox(restore, copyResult, export), nil, nil, content), ws.win)
	dlg.Resize(fyne.NewSize(800, 600))
	dlg.Show()
}

// saveSnapshot appends only changed data, so concurrent windows and processes retain their own history.
func (ws *Workspace) saveSnapshot() {
	if appStore == nil || snapshotsBlocked.Load() {
		return
	}
	data, err := ws.encodeWorkspace()
	if err == nil && string(data) != ws.lastSnapshot {
		err = appStore.Append("workspace", data)
		if err == nil {
			ws.lastSnapshot = string(data)
		}
	}
	if err != nil {
		ws.snapshotError = err.Error()
	} else {
		ws.snapshotError = ""
	}
}

// restoreLatestSnapshot freezes all snapshot writers until recovery succeeds.
func (ws *Workspace) restoreLatestSnapshot() error {
	if appStore == nil {
		return nil
	}
	snapshotsBlocked.Store(true)
	entries, err := appStore.List("workspace", 1)
	if err == nil && len(entries) > 0 {
		err = ws.applyWorkspace(entries[0].Data)
		if err == nil {
			ws.lastSnapshot = string(entries[0].Data)
		}
	}
	if err != nil {
		ws.snapshotError = "恢复失败，自动保存已暂停；请在调试菜单重试：" + err.Error()
		return err
	}
	ws.snapshotError = ""
	snapshotsBlocked.Store(false)
	return nil
}
func (ws *Workspace) retrySnapshotRecovery() {
	if err := ws.restoreLatestSnapshot(); err != nil {
		dialog.ShowError(fmt.Errorf("恢复工作区失败，自动保存仍暂停：%w", err), ws.win)
		return
	}
	dialog.ShowInformation("工作区恢复", "工作区恢复完成，自动保存已启用。", ws.win)
}
