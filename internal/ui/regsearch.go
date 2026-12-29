package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"modbus-ai-studio/internal/regsearch"
	"modbus-ai-studio/internal/slavescan"
)

const (
	prefRSStageMode = "regsearch.stageMode"
	prefRSFrom      = "regsearch.from"
	prefRSTo        = "regsearch.to"
	prefRSSlaveTmo  = "regsearch.slaveTmo"
	prefRSProbeAddr = "regsearch.probeAddr"
	prefRSSlaves    = "regsearch.slaves"
	prefRSRangeMode = "regsearch.rangeMode"
	prefRSRange     = "regsearch.range"
	prefRSStrategy  = "regsearch.strategy"
	prefRSFC03      = "regsearch.fc03"
	prefRSFC04      = "regsearch.fc04"
	prefRSFC01      = "regsearch.fc01"
	prefRSFC02      = "regsearch.fc02"
	prefRSChunk     = "regsearch.chunk"
	prefRSDelay     = "regsearch.delay"
)

type regSearchRow struct {
	key   string
	cols  [7]string
	slave byte
	area  modbus.Area
	off   uint16
	cand  *regsearch.Candidate
	entry *regsearch.RegisterEntry
	span  *regsearch.AddressSpan
}

type regSearchTool struct {
	snapshot     func() regsearch.Snapshot
	ws           *Workspace
	win          fyne.Window
	applyPresets func([]byte)
	stopActive   func()
}

// openRegSearchDialog opens the standalone resizable "搜索站号与寄存器（只读）" window.
// If already open for this workspace, it brings the window to front and optionally fills presetSlaves.
func (ws *Workspace) openRegSearchDialog(presetSlaves ...byte) {
	if ws.rejectWhileProbing("搜索寄存器") {
		return
	}
	if t := ws.regSearch; t != nil {
		if len(presetSlaves) > 0 && t.applyPresets != nil {
			t.applyPresets(presetSlaves)
		}
		t.win.Show()
		t.win.RequestFocus()
		return
	}
	if ws.scanRunning {
		dialog.ShowError(errors.New("正在执行站号或寄存器搜索，请等待结束或先停止"), ws.win)
		return
	}

	win := ws.app.NewWindow(fmt.Sprintf("搜索站号与寄存器（只读）· 窗口 %d", ws.no))
	prefs := ws.app.Preferences()

	stageMode := widget.NewSelect([]string{"先搜站号再搜寄存器", "直接搜索指定站号"}, nil)
	fromEntry := intEntry(prefs.IntWithFallback(prefRSFrom, 1))
	toEntry := intEntry(prefs.IntWithFallback(prefRSTo, 247))
	slaveTmoEntry := intEntry(prefs.IntWithFallback(prefRSSlaveTmo, 200))
	probeAddrEntry := widget.NewEntry()
	probeAddrEntry.SetPlaceHolder("可选：阶段1优先试探地址，如 40101")
	probeAddrEntry.SetText(prefs.StringWithFallback(prefRSProbeAddr, ""))
	slavesEntry := widget.NewEntry()
	slavesEntry.SetPlaceHolder("例如 1, 2, 5")

	savedSlaves := prefs.StringWithFallback(prefRSSlaves, strconv.Itoa(ws.firstSlave()))
	savedStage := prefs.StringWithFallback(prefRSStageMode, "先搜站号再搜寄存器")
	if savedStage != "先搜站号再搜寄存器" && savedStage != "直接搜索指定站号" {
		savedStage = "先搜站号再搜寄存器"
	}
	slavesEntry.SetText(savedSlaves)
	stageMode.SetSelected(savedStage)

	applyPresetSlaves := func(ids []byte) {
		if len(ids) == 0 {
			return
		}
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = strconv.Itoa(int(id))
		}
		slavesEntry.SetText(strings.Join(parts, ", "))
		stageMode.SetSelected("直接搜索指定站号")
	}
	if len(presetSlaves) > 0 {
		applyPresetSlaves(presetSlaves)
	}

	rangeMode := widget.NewSelect([]string{"分段搜索", "全量搜索 (0–65535)"}, nil)
	savedRangeMode := prefs.StringWithFallback(prefRSRangeMode, "分段搜索")
	if savedRangeMode != "分段搜索" && savedRangeMode != "全量搜索 (0–65535)" {
		savedRangeMode = "分段搜索"
	}
	rangeMode.SetSelected(savedRangeMode)
	rangeEntry := widget.NewEntry()
	rangeEntry.SetText(prefs.StringWithFallback(prefRSRange, "0:2000"))
	rangeEntry.SetPlaceHolder("如 40001:200, 41001:100 或 0-1999")
	strategySel := widget.NewSelect([]string{"快速探查（可能漏点）", "精确全量（较慢）"}, nil)
	savedStrat := prefs.StringWithFallback(prefRSStrategy, "快速探查（可能漏点）")
	if strings.HasPrefix(savedStrat, "精确全量") {
		savedStrat = "精确全量（较慢）"
	}
	if savedStrat != "快速探查（可能漏点）" && savedStrat != "精确全量（较慢）" {
		savedStrat = "快速探查（可能漏点）"
	}
	strategySel.SetSelected(savedStrat)

	syncFields := func() {
		direct := stageMode.Selected == "直接搜索指定站号"
		if direct {
			fromEntry.Disable()
			toEntry.Disable()
			slaveTmoEntry.Disable()
			probeAddrEntry.Disable()
			slavesEntry.Enable()
		} else {
			fromEntry.Enable()
			toEntry.Enable()
			slaveTmoEntry.Enable()
			probeAddrEntry.Enable()
			slavesEntry.Disable()
		}
		if rangeMode.Selected == "全量搜索 (0–65535)" {
			rangeEntry.Disable()
			strategySel.Enable()
		} else {
			rangeEntry.Enable()
			strategySel.Disable()
		}
	}
	stageMode.OnChanged = func(string) { syncFields() }
	rangeMode.OnChanged = func(string) { syncFields() }
	syncFields()

	chkFC03 := widget.NewCheck("FC03 保持(4x)", nil)
	chkFC03.SetChecked(prefs.BoolWithFallback(prefRSFC03, true))
	chkFC04 := widget.NewCheck("FC04 输入(3x)", nil)
	chkFC04.SetChecked(prefs.BoolWithFallback(prefRSFC04, true))
	chkFC01 := widget.NewCheck("FC01 线圈(0x)", nil)
	chkFC01.SetChecked(prefs.BoolWithFallback(prefRSFC01, false))
	chkFC02 := widget.NewCheck("FC02 离散(1x)", nil)
	chkFC02.SetChecked(prefs.BoolWithFallback(prefRSFC02, false))

	// Advanced matching & link pacing fields (in collapsible accordion).
	valEntry := widget.NewEntry()
	valEntry.SetPlaceHolder("可选：目标数值，如 23.5")
	tolEntry := widget.NewEntry()
	tolEntry.SetText("0.05")
	tryScalesChk := widget.NewCheck("尝试常用倍率 (0.1/0.01…)", nil)
	hexEntry := widget.NewEntry()
	hexEntry.SetPlaceHolder("可选：Hex 字节，如 41BC147B")
	strEntry := widget.NewEntry()
	strEntry.SetPlaceHolder("可选：ASCII 文本，如 SN123")
	chunkEntry := intEntry(prefs.IntWithFallback(prefRSChunk, regsearch.DefaultChunkRegs))
	delayEntry := intEntry(prefs.IntWithFallback(prefRSDelay, 0))

	savePrefs := func() {
		prefs.SetString(prefRSStageMode, stageMode.Selected)
		prefs.SetInt(prefRSFrom, atoi(fromEntry))
		prefs.SetInt(prefRSTo, atoi(toEntry))
		prefs.SetInt(prefRSSlaveTmo, atoi(slaveTmoEntry))
		prefs.SetString(prefRSProbeAddr, strings.TrimSpace(probeAddrEntry.Text))
		prefs.SetString(prefRSSlaves, strings.TrimSpace(slavesEntry.Text))
		prefs.SetString(prefRSRangeMode, rangeMode.Selected)
		prefs.SetString(prefRSRange, strings.TrimSpace(rangeEntry.Text))
		prefs.SetString(prefRSStrategy, strategySel.Selected)
		prefs.SetBool(prefRSFC03, chkFC03.Checked)
		prefs.SetBool(prefRSFC04, chkFC04.Checked)
		prefs.SetBool(prefRSFC01, chkFC01.Checked)
		prefs.SetBool(prefRSFC02, chkFC02.Checked)
		prefs.SetInt(prefRSChunk, atoi(chunkEntry))
		prefs.SetInt(prefRSDelay, atoi(delayEntry))
	}

	statusLabel := widget.NewLabel("仅执行只读 FC01–04 扫描；支持先单独搜站号再勾选扫寄存器、本地零发包多维筛选、选中行多类型解码预览，以及导出/导入点表。")
	statusLabel.Wrapping = fyne.TextWrapWord
	prog := widget.NewProgressBar()
	prog.Min, prog.Max = 0, 1

	// Stage 1 discovered-slave interactive picker bar.
	slavePickContainer := container.NewHBox()
	slavePickWrap := container.NewVBox()
	slavePickWrap.Hide()
	var slaveChecks map[byte]*widget.Check

	// Filter & sort bar controls.
	filterOptions := []string{"可用且非 0", "全部可用", "仅全 0", "仅变化中", "仅异常段", "全部"}
	filterMap := map[string]string{
		"可用且非 0": "nonzero",
		"全部可用":   "usable",
		"仅全 0":   "zero",
		"仅变化中":   "changed",
		"仅异常段":   "error",
		"全部":     "all",
	}
	filterSel := widget.NewSelect(filterOptions, nil)
	filterSel.SetSelected("全部可用")

	slaveFilterSel := widget.NewSelect([]string{"全部站号"}, nil)
	slaveFilterSel.SetSelected("全部站号")

	areaFilterOptions := []string{"全部区域", "4x (保持)", "3x (输入)", "0x (线圈)", "1x (离散)"}
	areaFilterMap := map[string]modbus.Area{
		"全部区域":    modbus.AreaNone,
		"4x (保持)": modbus.AreaHoldingRegisters,
		"3x (输入)": modbus.AreaInputRegisters,
		"0x (线圈)": modbus.AreaCoils,
		"1x (离散)": modbus.AreaDiscreteInputs,
	}
	areaFilterSel := widget.NewSelect(areaFilterOptions, nil)
	areaFilterSel.SetSelected("全部区域")

	minValEntry := widget.NewEntry()
	minValEntry.SetPlaceHolder("最小值")
	maxValEntry := widget.NewEntry()
	maxValEntry.SetPlaceHolder("最大值")

	keywordEntry := widget.NewEntry()
	keywordEntry.SetPlaceHolder("按地址、值、Hex、站号即时筛选（零发包）…")

	sortOptions := []string{"按地址", "按站号", "按区域", "按类型", "按数值", "按Hex", "按变化"}
	sortMap := map[string]string{
		"按地址":  "addr",
		"按站号":  "slave",
		"按区域":  "area",
		"按类型":  "type",
		"按数值":  "value",
		"按Hex": "hex",
		"按变化":  "changed",
	}
	sortSel := widget.NewSelect(sortOptions, nil)
	sortSel.SetSelected("按地址")
	sortDesc := false
	var sortDirBtn *widget.Button

	countBadge := widget.NewLabel("0 项")

	// Multi-type live decode preview panel for selected row.
	decodeTitle := widget.NewLabel("选中行多类型即时解码预览（零发包）：点击表格任意一行查看 UINT16 / INT16 / 32位 / FLOAT32 / ASCII / 二进制位")
	decodeTitle.TextStyle = fyne.TextStyle{Bold: true}
	decodeBody := widget.NewLabel("—")
	decodeBody.Wrapping = fyne.TextWrapWord
	decodeCard := container.NewVBox(widget.NewSeparator(), decodeTitle, decodeBody)

	var (
		undoSnap        *regsearch.Snapshot
		undoBtn         *widget.Button
		fieldButtons    []*widget.Button
		hasSnap         bool
		snap            regsearch.Snapshot
		currentView     regsearch.FilterView
		rows            []regSearchRow
		checkedKeys     = make(map[string]bool)
		headers         = [8]string{"选", "站号", "区域", "地址", "类型 / 字节序", "当前值", "Hex", "标记"}
		selectedRow     = -1
		closed          bool
		cancelRun       context.CancelFunc
		syncingFilters  bool
		updateSlaveBar  func()
		startStage2Only func([]byte)
	)

	var (
		scanSlavesBtn, startBtn, stopBtn, resumeBtn *widget.Button
		quickChangedBtn, refineBtn, loadSnapBtn     *widget.Button
		selectAllBtn, clearSelBtn                   *widget.Button
		openWinBtn, batchWinBtn, importPointsBtn    *widget.Button
		csvBtn, mdBtn, saveSnapBtn, copyBtn         *widget.Button
		tbl                                         *widget.Table
	)

	updateCountBadge := func() {
		selCnt := 0
		for _, r := range rows {
			if checkedKeys[r.key] {
				selCnt++
			}
		}
		if selCnt > 0 {
			countBadge.SetText(fmt.Sprintf("已选 %d / %d 项", selCnt, len(rows)))
		} else {
			countBadge.SetText(fmt.Sprintf("%d 项", len(rows)))
		}
	}

	updateDecodePreview := func(rowIdx int) {
		if !hasSnap || rowIdx < 0 || rowIdx >= len(rows) {
			decodeTitle.SetText("选中行多类型即时解码预览（零发包）：点击表格任意一行查看 UINT16 / INT16 / 32位 / FLOAT32 / ASCII / 二进制位")
			decodeBody.SetText("—")
			return
		}
		r := rows[rowIdx]
		if r.span != nil {
			decodeTitle.SetText(fmt.Sprintf("异常段详情：Slave %d · %s · %s", r.span.Slave, r.span.AreaName, r.span.RefSpan))
			decodeBody.SetText(fmt.Sprintf("状态：%s · 数量：%d · 起始偏移：%d · 异常码：0x%02X",
				r.span.State, r.span.Count, r.span.Start, r.span.ExcCode))
			return
		}
		ref := modbus.Reference(r.area, r.off)
		decodeTitle.SetText(fmt.Sprintf("选中行多类型解码预览（零发包）：Slave %d · %s · %s（偏移 %d）",
			r.slave, r.cols[1], ref, r.off))
		items := regsearch.DecodeAt(snap, r.slave, r.area, r.off)
		if len(items) == 0 {
			decodeBody.SetText("当前快照缺少该偏移的原始寄存器数据。")
			return
		}
		parts := make([]string, 0, len(items))
		for _, it := range items {
			parts = append(parts, fmt.Sprintf("%s: %s", it.Label, it.Value))
		}
		decodeBody.SetText(strings.Join(parts, "   |   "))
	}

	// activeTargetView returns a FilterView containing only checked rows (when >=1 row is checked),
	// or the full currentView when no rows are explicitly checked.
	activeTargetView := func() (regsearch.FilterView, int) {
		selCnt := 0
		for _, r := range rows {
			if checkedKeys[r.key] {
				selCnt++
			}
		}
		if selCnt == 0 {
			return currentView, len(rows)
		}
		sub := regsearch.FilterView{Filter: currentView.Filter}
		for _, r := range rows {
			if !checkedKeys[r.key] {
				continue
			}
			if r.span != nil {
				sub.Spans = append(sub.Spans, *r.span)
			} else if r.cand != nil {
				sub.Candidates = append(sub.Candidates, *r.cand)
			} else if r.entry != nil {
				sub.Entries = append(sub.Entries, *r.entry)
			}
		}
		return sub, selCnt
	}

	tbl = widget.NewTable(
		func() (int, int) { return len(rows), len(headers) },
		func() fyne.CanvasObject {
			lbl := widget.NewLabel("")
			lbl.Truncation = fyne.TextTruncateEllipsis
			return lbl
		},
		func(id widget.TableCellID, obj fyne.CanvasObject) {
			lbl := obj.(*widget.Label)
			if id.Row < 0 || id.Row >= len(rows) || id.Col < 0 || id.Col >= len(headers) {
				lbl.SetText("")
				return
			}
			if id.Col == 0 {
				if checkedKeys[rows[id.Row].key] {
					lbl.SetText("☑")
				} else {
					lbl.SetText("☐")
				}
				return
			}
			lbl.SetText(rows[id.Row].cols[id.Col-1])
		},
	)
	tbl.ShowHeaderRow = true
	tbl.CreateHeader = func() fyne.CanvasObject {
		lbl := widget.NewLabel("")
		lbl.TextStyle = fyne.TextStyle{Bold: true}
		return lbl
	}
	tbl.UpdateHeader = func(id widget.TableCellID, obj fyne.CanvasObject) {
		lbl := obj.(*widget.Label)
		if id.Row == -1 && id.Col >= 0 && id.Col < len(headers) {
			lbl.SetText(headers[id.Col])
		} else {
			lbl.SetText("")
		}
	}
	colWidths := [8]float32{36, 56, 52, 92, 134, 150, 130, 190}
	for i, w := range colWidths {
		tbl.SetColumnWidth(i, w)
	}
	tbl.OnSelected = func(id widget.TableCellID) {
		if id.Row < 0 || id.Row >= len(rows) {
			return
		}
		selectedRow = id.Row
		if id.Col == 0 {
			k := rows[id.Row].key
			if checkedKeys[k] {
				delete(checkedKeys, k)
			} else {
				checkedKeys[k] = true
			}
			updateCountBadge()
			tbl.RefreshItem(id)
			tbl.UnselectAll()
		}
		updateDecodePreview(id.Row)
	}

	syncDynamicFilterDropdowns := func() {
		syncingFilters = true
		defer func() { syncingFilters = false }()
		prevSlave := slaveFilterSel.Selected
		opts := []string{"全部站号"}
		for _, id := range regsearch.UniqueSlaves(snap) {
			opts = append(opts, fmt.Sprintf("Slave %d", id))
		}
		slaveFilterSel.Options = opts
		found := false
		for _, o := range opts {
			if o == prevSlave {
				found = true
				break
			}
		}
		if found {
			slaveFilterSel.SetSelected(prevSlave)
		} else {
			slaveFilterSel.SetSelected("全部站号")
		}
	}

	refreshList := func() {
		rows = nil
		selectedRow = -1
		tbl.UnselectAll()
		if !hasSnap {
			checkedKeys = make(map[string]bool)
			updateCountBadge()
			updateDecodePreview(-1)
			slavePickWrap.Hide()
			tbl.Refresh()
			return
		}
		if updateSlaveBar != nil {
			updateSlaveBar()
		}

		preset := filterMap[filterSel.Selected]
		f, err := regsearch.FilterFromPreset(preset)
		if err != nil {
			f = regsearch.FilterSpec{Preset: "nonzero", Usable: true, NonZero: true}
		}
		if strings.HasPrefix(slaveFilterSel.Selected, "Slave ") {
			if n, perr := strconv.Atoi(strings.TrimPrefix(slaveFilterSel.Selected, "Slave ")); perr == nil && n >= 1 && n <= 255 {
				f.Slave = byte(n)
			}
		}
		if a, ok := areaFilterMap[areaFilterSel.Selected]; ok {
			f.Area = a
		}
		if mnText := strings.TrimSpace(minValEntry.Text); mnText != "" {
			if v, perr := strconv.ParseFloat(mnText, 64); perr == nil {
				f.Min = &v
			}
		}
		if mxText := strings.TrimSpace(maxValEntry.Text); mxText != "" {
			if v, perr := strconv.ParseFloat(mxText, 64); perr == nil {
				f.Max = &v
			}
		}
		f.Text = strings.TrimSpace(keywordEntry.Text)
		currentView = regsearch.FilterSnapshot(snap, f)
		regsearch.SortFilterView(&currentView, sortMap[sortSel.Selected], sortDesc)

		rowCount := len(currentView.Entries)
		if f.ErrorsOnly {
			rowCount = len(currentView.Spans)
		} else if len(currentView.Candidates) > 0 {
			rowCount = len(currentView.Candidates)
		}
		rows = make([]regSearchRow, 0, rowCount)
		if f.ErrorsOnly {
			headers = [8]string{"选", "站号", "区域", "地址区间", "数量", "状态", "异常码", "说明"}
			for i := range currentView.Spans {
				sp := &currentView.Spans[i]
				exc := "—"
				if sp.ExcCode != 0 {
					exc = fmt.Sprintf("0x%02X", sp.ExcCode)
				}
				rows = append(rows, regSearchRow{
					key:   fmt.Sprintf("sp:%d:%d:%d:%d", sp.Slave, sp.Area, sp.Start, sp.End),
					slave: sp.Slave,
					area:  sp.Area,
					off:   sp.Start,
					cols: [7]string{
						strconv.Itoa(int(sp.Slave)),
						sp.AreaName,
						sp.RefSpan,
						strconv.Itoa(sp.Count),
						string(sp.State),
						exc,
						fmt.Sprintf("起始偏移 %d", sp.Start),
					},
					span: sp,
				})
			}
		} else if len(currentView.Candidates) > 0 {
			headers = [8]string{"选", "站号", "区域", "地址", "类型 / 字节序", "当前值", "Hex", "标记"}
			for i := range currentView.Candidates {
				c := &currentView.Candidates[i]
				tag := ""
				if c.ToggleMask != 0 {
					tag = regsearch.BitLabel(c.ToggleMask)
				} else if c.Changed {
					tag = fmt.Sprintf("变化 (%s→%s)", c.PrevValueText, c.ValueText)
				} else if c.BatchOnly && c.Zero {
					tag = "批量全0"
				} else if c.Scale != 0 && c.Scale != 1 {
					tag = fmt.Sprintf("倍率 ×%g", c.Scale)
				}
				typOrd := string(c.Type)
				if c.Order != "" {
					typOrd += " " + string(c.Order)
				}
				rows = append(rows, regSearchRow{
					key:   fmt.Sprintf("c:%d:%d:%d:%s:%s:%g", c.Slave, c.Area, c.Offset, c.Type, c.Order, c.Scale),
					slave: c.Slave,
					area:  c.Area,
					off:   c.Offset,
					cols: [7]string{
						strconv.Itoa(int(c.Slave)),
						c.AreaName,
						c.Ref,
						typOrd,
						c.ValueText,
						c.Hex,
						tag,
					},
					cand: c,
				})
			}
		} else {
			headers = [8]string{"选", "站号", "区域", "地址", "类型", "原始值", "Hex", "标记"}
			for i := range currentView.Entries {
				e := &currentView.Entries[i]
				tag := ""
				if e.ToggleMask != 0 {
					tag = regsearch.BitLabel(e.ToggleMask)
				} else if e.PrevRaw != nil {
					tag = fmt.Sprintf("%d → %d", *e.PrevRaw, e.Raw)
				} else if e.BatchOnly && e.Zero {
					tag = "批量全0"
				}
				dt := "UINT16"
				if e.Area == modbus.AreaCoils || e.Area == modbus.AreaDiscreteInputs {
					dt = "BOOL"
				}
				rows = append(rows, regSearchRow{
					key:   fmt.Sprintf("e:%d:%d:%d", e.Slave, e.Area, e.Offset),
					slave: e.Slave,
					area:  e.Area,
					off:   e.Offset,
					cols: [7]string{
						strconv.Itoa(int(e.Slave)),
						e.AreaName,
						e.Ref,
						dt,
						strconv.FormatUint(uint64(e.Raw), 10),
						fmt.Sprintf("%04X", e.Raw),
						tag,
					},
					entry: e,
				})
			}
		}

		// Prune checkedKeys that no longer exist in current rows.
		live := make(map[string]bool, len(rows))
		for _, r := range rows {
			if checkedKeys[r.key] {
				live[r.key] = true
			}
		}
		checkedKeys = live
		updateCountBadge()
		updateDecodePreview(-1)

		resumeHint := ""
		if regsearch.CanResume(snap) {
			resumeHint = "（已中断，可点“断点续扫”继续）"
		}
		statusLabel.SetText(fmt.Sprintf("已扫描站号 %d · 请求 %d · 可用 %d（非0 %d / 全0 %d）· 异常段 %d · 当前筛选[%s]：%d 项%s",
			snap.Summary.SlavesScanned, snap.Summary.Requests, snap.Summary.ReadableEntries,
			snap.Summary.NonZeroEntries, snap.Summary.ZeroEntries, snap.Summary.ErrorSpans,
			filterSel.Selected, len(rows), resumeHint))
		tbl.Refresh()
	}

	setRunning := func(running bool) {
		for _, b := range fieldButtons {
			if running || !hasSnap || len(snap.Entries) == 0 {
				b.Disable()
			} else {
				b.Enable()
			}
		}
		if running || undoSnap == nil {
			undoBtn.Disable()
		} else {
			undoBtn.Enable()
		}
		if running {
			scanSlavesBtn.Disable()
			startBtn.Disable()
			resumeBtn.Disable()
			quickChangedBtn.Disable()
			refineBtn.Disable()
			loadSnapBtn.Disable()
			stopBtn.Enable()
		} else {
			scanSlavesBtn.Enable()
			startBtn.Enable()
			stopBtn.Disable()
			loadSnapBtn.Enable()
			if hasSnap && regsearch.CanResume(snap) {
				resumeBtn.Enable()
			} else {
				resumeBtn.Disable()
			}
			hasEntries := hasSnap && (len(snap.Entries) > 0 || len(snap.Candidates) > 0)
			if hasEntries {
				quickChangedBtn.Enable()
				refineBtn.Enable()
				openWinBtn.Enable()
				batchWinBtn.Enable()
				importPointsBtn.Enable()
				csvBtn.Enable()
				mdBtn.Enable()
				saveSnapBtn.Enable()
				copyBtn.Enable()
			} else if hasSnap {
				quickChangedBtn.Disable()
				refineBtn.Disable()
				openWinBtn.Disable()
				batchWinBtn.Disable()
				importPointsBtn.Disable()
				csvBtn.Enable()
				mdBtn.Enable()
				saveSnapBtn.Enable()
				copyBtn.Enable()
			} else {
				quickChangedBtn.Disable()
				refineBtn.Disable()
				openWinBtn.Disable()
				batchWinBtn.Disable()
				importPointsBtn.Disable()
				csvBtn.Disable()
				mdBtn.Disable()
				saveSnapBtn.Disable()
				copyBtn.Disable()
			}
		}
	}

	updateSlaveBar = func() {
		if len(snap.SlaveHits) == 0 {
			slavePickWrap.Hide()
			return
		}
		slaveChecks = make(map[byte]*widget.Check, len(snap.SlaveHits))
		slavePickContainer.Objects = nil
		for _, h := range snap.SlaveHits {
			id := h.Slave
			chk := widget.NewCheck(fmt.Sprintf("Slave %d (%.1fms)", id, h.RTTMS), nil)
			chk.SetChecked(true)
			slaveChecks[id] = chk
			slavePickContainer.Add(chk)
		}
		scanPickedBtn := widget.NewButton("扫描已选站号", func() {
			var picked []byte
			for _, h := range snap.SlaveHits {
				if c := slaveChecks[h.Slave]; c != nil && c.Checked {
					picked = append(picked, h.Slave)
				}
			}
			if len(picked) == 0 {
				dialog.ShowError(errors.New("请至少勾选一个已发现的站号"), win)
				return
			}
			if startStage2Only != nil {
				startStage2Only(picked)
			}
		})
		scanPickedBtn.Importance = widget.HighImportance
		pickAllBtn := widget.NewButton("全选站号", func() {
			for _, c := range slaveChecks {
				c.SetChecked(true)
			}
		})
		clearPickBtn := widget.NewButton("清空站号", func() {
			for _, c := range slaveChecks {
				c.SetChecked(false)
			}
		})
		slavePickWrap.Objects = []fyne.CanvasObject{
			container.NewBorder(nil, nil,
				widget.NewLabel(fmt.Sprintf("阶段 1 发现 %d 个站号：", len(snap.SlaveHits))),
				container.NewHBox(pickAllBtn, clearPickBtn, scanPickedBtn),
				container.NewHScroll(slavePickContainer),
			),
		}
		slavePickWrap.Show()
		slavePickWrap.Refresh()
	}

	onFilterChange := func(string) {
		if syncingFilters {
			return
		}
		refreshList()
	}
	filterSel.OnChanged = onFilterChange
	slaveFilterSel.OnChanged = onFilterChange
	areaFilterSel.OnChanged = onFilterChange
	minValEntry.OnChanged = onFilterChange
	maxValEntry.OnChanged = onFilterChange
	keywordEntry.OnChanged = onFilterChange
	sortSel.OnChanged = onFilterChange

	sortDirBtn = widget.NewButton("↑ 升序", func() {
		sortDesc = !sortDesc
		if sortDesc {
			sortDirBtn.SetText("↓ 降序")
		} else {
			sortDirBtn.SetText("↑ 升序")
		}
		refreshList()
	})

	selectedAreas := func() []modbus.Area {
		var out []modbus.Area
		if chkFC03.Checked {
			out = append(out, modbus.AreaHoldingRegisters)
		}
		if chkFC04.Checked {
			out = append(out, modbus.AreaInputRegisters)
		}
		if chkFC01.Checked {
			out = append(out, modbus.AreaCoils)
		}
		if chkFC02.Checked {
			out = append(out, modbus.AreaDiscreteInputs)
		}
		return out
	}

	buildSearchSpec := func() (regsearch.SearchSpec, error) {
		areas := selectedAreas()
		if len(areas) == 0 {
			return regsearch.SearchSpec{}, errors.New("请至少勾选一个数据区（FC01–04）")
		}
		chunkVal := atoi(chunkEntry)
		if strings.TrimSpace(chunkEntry.Text) == "" {
			chunkVal = regsearch.DefaultChunkRegs
		}
		delayMS := atoi(delayEntry)
		spec := regsearch.SearchSpec{
			Areas:        areas,
			Mode:         regsearch.ModeSegmented,
			Timeout:      500 * time.Millisecond,
			ChunkRegs:    chunkVal,
			RequestDelay: time.Duration(delayMS) * time.Millisecond,
		}
		if rangeMode.Selected == "全量搜索 (0–65535)" {
			spec.Mode = regsearch.ModeFull
			if strings.HasPrefix(strategySel.Selected, "精确全量") {
				spec.Strategy = regsearch.StrategyExact
			} else {
				spec.Strategy = regsearch.StrategyFast
			}
		} else {
			rngs, err := regsearch.ParseRanges(rangeEntry.Text)
			if err != nil {
				return regsearch.SearchSpec{}, err
			}
			spec.Ranges = rngs
		}

		valText := strings.TrimSpace(valEntry.Text)
		hexText := strings.TrimSpace(hexEntry.Text)
		strText := strings.TrimSpace(strEntry.Text)
		qCount := 0
		if valText != "" {
			qCount++
		}
		if hexText != "" {
			qCount++
		}
		if strText != "" {
			qCount++
		}
		if qCount > 1 {
			return regsearch.SearchSpec{}, errors.New("目标数值、Hex 字节与 ASCII 文本一次只能填一项")
		}
		if valText != "" {
			v, err := strconv.ParseFloat(valText, 64)
			if err != nil {
				return regsearch.SearchSpec{}, fmt.Errorf("目标数值 %q 无效", valText)
			}
			tol, err := strconv.ParseFloat(strings.TrimSpace(tolEntry.Text), 64)
			if err != nil || tol < 0 {
				return regsearch.SearchSpec{}, errors.New("容差应为非负数字")
			}
			spec.Query = regsearch.Query{
				Kind:            regsearch.QueryNumber,
				Target:          v,
				Tolerance:       tol,
				TryCommonScales: tryScalesChk.Checked,
			}
		} else if hexText != "" {
			spec.Query = regsearch.Query{Kind: regsearch.QueryHex, Hex: hexText}
		} else if strText != "" {
			spec.Query = regsearch.Query{Kind: regsearch.QueryString, Needle: strText}
		}
		return spec, nil
	}

	makeProgressSink := func(started time.Time) func(regsearch.Progress) {
		var (
			progMu      sync.Mutex
			latestProg  regsearch.Progress
			progPending atomic.Bool
		)
		return func(p regsearch.Progress) {
			progMu.Lock()
			latestProg = p
			progMu.Unlock()
			if !progPending.CompareAndSwap(false, true) {
				return
			}
			uiDo(func() {
				progPending.Store(false)
				if closed || ws.closed {
					return
				}
				progMu.Lock()
				cur := latestProg
				progMu.Unlock()
				if cur.TotalUnits > 0 {
					prog.SetValue(float64(cur.DoneUnits) / float64(cur.TotalUnits))
				}
				eta := regsearch.FormatElapsedAndETA(time.Since(started), cur.DoneUnits, cur.TotalUnits)
				statusLabel.SetText(fmt.Sprintf("[%s] Slave %d 偏移 %d · 可用 %d（非0 %d）· 请求 %d · %s %s",
					cur.Stage, cur.Slave, cur.Offset, cur.Hits, cur.NonZero, cur.Requests, eta, cur.Note))
			})
		}
	}

	launchDiscover := func(dspec regsearch.DiscoverSpec) {
		if ws.rejectWhileProbing("搜索寄存器") || ws.scanRunning || ws.closed {
			return
		}
		s := ws.session
		if s == nil || s.client == nil {
			dialog.ShowError(errors.New("请先连接设备后再在线搜索"), win)
			return
		}
		if err := dspec.Validate(); err != nil {
			dialog.ShowError(err, win)
			return
		}
		savePrefs()

		ctx, cancel := context.WithCancel(s.ctx)
		cancelRun = cancel
		ws.scanRunning = true
		for _, w := range ws.windows {
			w.refreshState()
		}
		prog.SetValue(0)
		statusLabel.SetText("正在等待当前读取窗口完成在途请求…")
		setRunning(true)
		started := time.Now()
		prevHits := append([]regsearch.SlaveHitSummary(nil), snap.SlaveHits...)

		go func() {
			ws.pollGate.Lock()
			var (
				res regsearch.Snapshot
				err error
				ran bool
			)
			if ctx.Err() == nil {
				ran = true
				res, err = regsearch.Discover(ctx, s.client, dspec, makeProgressSink(started))
			}
			ws.pollGate.Unlock()
			cancel()
			uiDo(func() {
				ws.scanRunning = false
				for _, w := range ws.windows {
					w.refreshState()
				}
				cancelRun = nil
				if closed || ws.closed {
					return
				}
				if ran && (err == nil || res.Summary.ReadableEntries > 0 || len(res.SlaveHits) > 0 || regsearch.CanResume(res)) {
					// Preserve prior Stage 1 slave hits when running Stage 2 directly from picked slaves.
					if !dspec.AutoScanSlaves && !dspec.SlavesOnly && len(res.SlaveHits) == 0 && len(prevHits) > 0 {
						res.SlaveHits = prevHits
					}
					hasSnap = true
					undoSnap = nil
					snap = res
					checkedKeys = make(map[string]bool)
					prog.SetValue(1)
					syncDynamicFilterDropdowns()
					refreshList()
					if dspec.SlavesOnly {
						statusLabel.SetText(fmt.Sprintf("阶段 1 完成（%s）：共发现 %d 个在线站号（请求 %d）。请在上方勾选目标站号后点击“扫描已选站号”。",
							regsearch.FormatElapsedAndETA(time.Since(started), 1, 1), len(res.SlaveHits), res.Summary.Requests))
					}
				} else if !ran {
					statusLabel.SetText("已取消本次搜索。")
				}
				setRunning(false)
				if err != nil {
					if errors.Is(err, modbus.ErrConnection) {
						dialog.ShowError(fmt.Errorf("搜索中途连接断开（已保留已完成结果）：%w", err), win)
					} else {
						dialog.ShowError(fmt.Errorf("搜索失败：%w", err), win)
					}
				}
			})
		}()
	}

	startStage2Only = func(ids []byte) {
		applyPresetSlaves(ids)
		spec, err := buildSearchSpec()
		if err != nil {
			dialog.ShowError(err, win)
			return
		}
		spec.Slaves = ids
		launchDiscover(regsearch.DiscoverSpec{Search: spec})
	}

	scanSlavesBtn = widget.NewButton("仅搜站号", func() {
		from, to := atoi(fromEntry), atoi(toEntry)
		stmo := time.Duration(atoi(slaveTmoEntry)) * time.Millisecond
		if err := slavescan.Validate(from, to, stmo); err != nil {
			dialog.ShowError(err, win)
			return
		}
		dspec := regsearch.DiscoverSpec{
			SlavesOnly:   true,
			FromSlave:    from,
			ToSlave:      to,
			SlaveTimeout: stmo,
		}
		if pa := strings.TrimSpace(probeAddrEntry.Text); pa != "" {
			p, err := slavescan.ParseProbe(pa)
			if err != nil {
				dialog.ShowError(fmt.Errorf("试探地址 %s：%v", pa, err), win)
				return
			}
			dspec.SlaveProbes = []slavescan.Probe{p}
		}
		launchDiscover(dspec)
	})

	startBtn = widget.NewButton("开始搜索", func() {
		spec, err := buildSearchSpec()
		if err != nil {
			dialog.ShowError(err, win)
			return
		}
		dspec := regsearch.DiscoverSpec{Search: spec}
		if stageMode.Selected == "直接搜索指定站号" {
			var ids []byte
			for _, raw := range strings.Split(slavesEntry.Text, ",") {
				t := strings.TrimSpace(raw)
				if t == "" {
					continue
				}
				n, err := strconv.Atoi(t)
				if err != nil || n < 1 || n > 255 {
					dialog.ShowError(fmt.Errorf("站号 %q 无效（应为 1–255）", raw), win)
					return
				}
				ids = append(ids, byte(n))
			}
			if len(ids) == 0 {
				dialog.ShowError(errors.New("请填写至少一个站号（1–255）"), win)
				return
			}
			dspec.Search.Slaves = ids
		} else {
			from, to := atoi(fromEntry), atoi(toEntry)
			stmo := time.Duration(atoi(slaveTmoEntry)) * time.Millisecond
			if err := slavescan.Validate(from, to, stmo); err != nil {
				dialog.ShowError(err, win)
				return
			}
			dspec.AutoScanSlaves = true
			dspec.FromSlave = from
			dspec.ToSlave = to
			dspec.SlaveTimeout = stmo
			if pa := strings.TrimSpace(probeAddrEntry.Text); pa != "" {
				p, err := slavescan.ParseProbe(pa)
				if err != nil {
					dialog.ShowError(fmt.Errorf("试探地址 %s：%v", pa, err), win)
					return
				}
				dspec.SlaveProbes = []slavescan.Probe{p}
			}
		}
		launchDiscover(dspec)
	})
	startBtn.Importance = widget.HighImportance

	stopBtn = widget.NewButton("停止", func() {
		if cancelRun != nil {
			cancelRun()
		}
	})
	stopBtn.Disable()

	resumeBtn = widget.NewButton("断点续扫", func() {
		if !hasSnap || !regsearch.CanResume(snap) || ws.scanRunning || ws.closed {
			return
		}
		s := ws.session
		if s == nil || s.client == nil {
			dialog.ShowError(errors.New("请先连接设备后再断点续扫"), win)
			return
		}
		ctx, cancel := context.WithCancel(s.ctx)
		cancelRun = cancel
		ws.scanRunning = true
		for _, w := range ws.windows {
			w.refreshState()
		}
		prog.SetValue(0)
		statusLabel.SetText("正在从上次中断游标继续扫描…")
		setRunning(true)
		started := time.Now()
		prevSnap := snap

		go func() {
			ws.pollGate.Lock()
			var (
				merged regsearch.Snapshot
				err    error
				ran    bool
			)
			if ctx.Err() == nil {
				ran = true
				merged, err = regsearch.Resume(ctx, s.client, prevSnap, 500*time.Millisecond, makeProgressSink(started))
			}
			ws.pollGate.Unlock()
			cancel()
			uiDo(func() {
				ws.scanRunning = false
				for _, w := range ws.windows {
					w.refreshState()
				}
				cancelRun = nil
				if closed || ws.closed {
					return
				}
				if ran {
					undoSnap = nil
					snap = merged
					hasSnap = true
					prog.SetValue(1)
					syncDynamicFilterDropdowns()
					refreshList()
				}
				setRunning(false)
				if err != nil {
					if errors.Is(err, modbus.ErrConnection) {
						dialog.ShowError(fmt.Errorf("断点续扫中途连接断开（已合并已完成结果）：%w", err), win)
					} else {
						dialog.ShowError(fmt.Errorf("断点续扫失败（已保留已完成结果）：%w", err), win)
					}
				}
			})
		}()
	})
	resumeBtn.Disable()

	showRound := func() {
		checkedKeys = make(map[string]bool)
		syncDynamicFilterDropdowns()
		syncingFilters = true
		filterSel.SetSelected("全部可用")
		minValEntry.SetText("")
		maxValEntry.SetText("")
		keywordEntry.SetText("")
		syncingFilters = false
		refreshList()
	}
	undoBtn = widget.NewButton("撤销上轮", func() {
		if undoSnap == nil || ws.scanRunning {
			return
		}
		snap = *undoSnap
		undoSnap = nil
		showRound()
		setRunning(false)
	})
	undoBtn.Disable()

	feedbackDelay := intEntry(0)
	responseTimeout := intEntry(500)
	runRefine := func(rspec regsearch.RefineSpec) {
		if !hasSnap || ws.scanRunning || ws.closed {
			return
		}
		s := ws.session
		if s == nil || s.client == nil {
			dialog.ShowError(errors.New("请先连接设备后再执行二次筛选"), win)
			return
		}
		waitMS, waitErr := strconv.Atoi(strings.TrimSpace(feedbackDelay.Text))
		timeoutMS, timeoutErr := strconv.Atoi(strings.TrimSpace(responseTimeout.Text))
		if waitErr != nil || waitMS < 0 || waitMS > 60000 || timeoutErr != nil || timeoutMS < 20 || timeoutMS > 10000 {
			dialog.ShowError(errors.New("反馈等待应为 0–60000 ms，单次超时应为 20–10000 ms"), win)
			return
		}
		rspec.Timeout = time.Duration(timeoutMS) * time.Millisecond
		if err := regsearch.ValidateRefineSpec(rspec); err != nil {
			dialog.ShowError(err, win)
			return
		}
		ctx, cancel := context.WithCancel(s.ctx)
		cancelRun = cancel
		ws.scanRunning = true
		for _, w := range ws.windows {
			w.refreshState()
		}
		prog.SetValue(0)
		statusLabel.SetText(fmt.Sprintf("等待设备反馈 %d ms 后重读候选地址…", waitMS))
		setRunning(true)
		started := time.Now()
		prevSnap := snap

		go func() {
			regsearch.WaitForFeedback(ctx, waitMS)
			ws.pollGate.Lock()
			var (
				res regsearch.Snapshot
				err error
				ran bool
			)
			if ctx.Err() == nil {
				ran = true
				res, err = regsearch.Refine(ctx, s.client, prevSnap, rspec, makeProgressSink(started))
			}
			ws.pollGate.Unlock()
			cancel()
			uiDo(func() {
				ws.scanRunning = false
				for _, w := range ws.windows {
					w.refreshState()
				}
				cancelRun = nil
				if closed || ws.closed {
					return
				}
				if ran && err == nil && !res.Summary.Canceled {
					undoSnap = &prevSnap
					snap = res
					prog.SetValue(1)
					showRound()
				} else {
					statusLabel.SetText("二次筛选未完成，已保留原搜索快照。")
				}
				setRunning(false)
				if err != nil {
					if errors.Is(err, modbus.ErrConnection) {
						dialog.ShowError(fmt.Errorf("二次筛选中途连接断开（已保留原快照）：%w", err), win)
					} else {
						dialog.ShowError(fmt.Errorf("二次筛选失败（已保留原快照）：%w", err), win)
					}
				}
			})
		}()
	}

	fieldRow := container.NewHBox(widget.NewLabel("现场寻点 · 操作后重读"))
	for _, action := range []struct {
		label string
		delta regsearch.RefineDelta
	}{
		{"增大", regsearch.DeltaInc}, {"减小", regsearch.DeltaDec}, {"保持不变", regsearch.DeltaUnchanged},
		{"回到初值", regsearch.DeltaInitial}, {"同一位翻转", regsearch.DeltaToggle},
	} {
		b := widget.NewButton(action.label, func() {
			runRefine(regsearch.RefineSpec{Filter: currentView.Filter, Delta: action.delta, Timeout: 500 * time.Millisecond})
		})
		b.Disable()
		fieldButtons = append(fieldButtons, b)
		fieldRow.Add(b)
	}
	quickChangedBtn = widget.NewButton("立刻找变化点", func() {
		runRefine(regsearch.RefineSpec{
			Filter:  currentView.Filter,
			Delta:   regsearch.DeltaChanged,
			Timeout: 500 * time.Millisecond,
		})
	})
	quickChangedBtn.Disable()

	refineBtn = widget.NewButton("二次筛选…", func() {
		if !hasSnap || ws.scanRunning || ws.closed {
			return
		}
		deltaSel := widget.NewSelect([]string{"变化了", "增大", "减小", "保持不变", "等于新值"}, nil)
		deltaSel.SetSelected("变化了")
		newVal := widget.NewEntry()
		newVal.SetPlaceHolder("选“等于新值”时填写")
		newTol := widget.NewEntry()
		newTol.SetText("0.05")
		items := []*widget.FormItem{
			widget.NewFormItem("变化条件", deltaSel),
			widget.NewFormItem("新目标值", newVal),
			widget.NewFormItem("容差", newTol),
		}
		dialog.ShowForm("二次筛选（仅重读当前筛选保留的候选地址）", "开始重读", "取消", items, func(ok bool) {
			if !ok || closed || ws.closed || ws.scanRunning {
				return
			}
			dmap := map[string]regsearch.RefineDelta{
				"变化了":  regsearch.DeltaChanged,
				"增大":   regsearch.DeltaInc,
				"减小":   regsearch.DeltaDec,
				"保持不变": regsearch.DeltaUnchanged,
				"等于新值": regsearch.DeltaEq,
			}
			rspec := regsearch.RefineSpec{
				Filter:  currentView.Filter,
				Delta:   dmap[deltaSel.Selected],
				Timeout: 500 * time.Millisecond,
			}
			if rspec.Delta == regsearch.DeltaEq {
				v, err := strconv.ParseFloat(strings.TrimSpace(newVal.Text), 64)
				if err != nil {
					dialog.ShowError(errors.New("请填写有效的新目标值"), win)
					return
				}
				tol, err := strconv.ParseFloat(strings.TrimSpace(newTol.Text), 64)
				if err != nil || tol < 0 {
					dialog.ShowError(errors.New("容差应为非负数字"), win)
					return
				}
				rspec.Target, rspec.Tolerance = v, tol
			}
			runRefine(rspec)
		}, win)
	})
	refineBtn.Disable()
	fieldRow.Add(quickChangedBtn)
	fieldRow.Add(refineBtn)
	fieldRow.Add(undoBtn)

	selectAllBtn = widget.NewButton("全选当前", func() {
		for _, r := range rows {
			checkedKeys[r.key] = true
		}
		updateCountBadge()
		tbl.Refresh()
	})
	clearSelBtn = widget.NewButton("取消勾选", func() {
		checkedKeys = make(map[string]bool)
		updateCountBadge()
		tbl.Refresh()
	})

	openWinBtn = widget.NewButton("新建读取窗口", func() {
		if len(rows) == 0 {
			dialog.ShowInformation("新建读取窗口", "当前筛选结果为空。", win)
			return
		}
		idx := selectedRow
		if idx < 0 || idx >= len(rows) {
			idx = 0
		}
		r := rows[idx]
		d := defaultDef()
		if r.cand != nil {
			d.Slave = r.cand.Slave
			d.Function = r.cand.Area.ReadFunction()
			d.Start = r.cand.Offset
			maxQty := 125
			if d.bits() {
				maxQty = 2000
			}
			d.Qty = min(max(1, regsearch.CandidateWordWidth(*r.cand)), maxQty, 65536-int(d.Start))
			if r.cand.Order != "" {
				d.Order = r.cand.Order
			}
			d.Kind = dataTypeToKind(r.cand.Type)
			if r.cand.Scale != 0 && r.cand.Scale != 1 {
				d.Name = fmt.Sprintf("发现 S%d %s (×%g)", r.cand.Slave, r.cand.Ref, r.cand.Scale)
			}
		} else if r.entry != nil {
			d.Slave = r.entry.Slave
			d.Function = r.entry.Area.ReadFunction()
			d.Start = r.entry.Offset
			d.Qty = 10
			if int(d.Start)+d.Qty > 65536 {
				d.Qty = 65536 - int(d.Start)
			}
			d.Kind = kindUnsigned
		} else {
			dialog.ShowInformation("新建读取窗口", "请先切换到“可用”或“非 0”视图选择可读寄存器。", win)
			return
		}
		w := ws.addWindow(d)
		ws.setCurrent(w)
		ws.win.RequestFocus()
	})
	openWinBtn.Disable()

	batchWinBtn = widget.NewButton("批量新建窗口", func() {
		if !hasSnap {
			return
		}
		targetView, _ := activeTargetView()
		plans := regsearch.BuildReadPlans(targetView, 16)
		if len(plans) == 0 {
			dialog.ShowInformation("批量新建窗口", "当前无可用于建窗的可读测点（请切换到“可用”或“非 0”视图）。", win)
			return
		}
		var lastWin *readWindow
		for _, p := range plans {
			d := defaultDef()
			d.Name = p.Name
			d.Slave = p.Slave
			d.Function = p.Area.ReadFunction()
			d.Start = p.Start
			d.Qty = p.Count
			if p.Order != "" {
				d.Order = p.Order
			}
			d.Kind = dataTypeToKind(p.Type)
			lastWin = ws.addWindow(d)
		}
		if lastWin != nil {
			ws.setCurrent(lastWin)
		}
		statusLabel.SetText(fmt.Sprintf("已按连续可读区间在主窗口批量新建 %d 个读取窗口（最多 16 个）。", len(plans)))
	})
	batchWinBtn.Disable()

	importPointsBtn = widget.NewButton("导入为点表…", func() {
		if !hasSnap {
			return
		}
		if currentView.Filter.ErrorsOnly {
			dialog.ShowInformation("导入为点表", "请先切换到“可用”或“非 0”视图再导入为点表。", win)
			return
		}
		if ws.importPreview || ws.importTask != nil {
			dialog.ShowInformation("导入为点表", "主窗口正在导入其他点表，请稍后重试。", win)
			return
		}
		targetView, cnt := activeTargetView()
		if cnt == 0 {
			dialog.ShowInformation("导入为点表", "当前没有可导入的测点。", win)
			return
		}
		ws.fileTask(win, "转换搜索结果为点表", "正在生成并校验点表草稿", func(ctx context.Context) (func(), error) {
			data, err := regsearch.ExportDraftCSV(targetView)
			if err != nil {
				return nil, err
			}
			imp, meta, parseErr := points.ParseCSVPreview(ctx, data, points.CSVDecodeOptions{}, nil)
			return func() {
				if ws.importPreview || ws.importTask != nil {
					dialog.ShowInformation("导入为点表", "已有其他点表正在导入，请稍后重试。", win)
					return
				}
				ws.win.RequestFocus()
				ws.csvPreview("寄存器搜索点表.csv", data, imp, meta, parseErr)
			}, nil
		})
	})
	importPointsBtn.Disable()

	csvBtn = widget.NewButton("导出结果 CSV", func() {
		if !hasSnap {
			return
		}
		targetView, _ := activeTargetView()
		data, err := regsearch.ExportDraftCSV(targetView)
		if err != nil {
			dialog.ShowError(err, win)
			return
		}
		name := "regsearch-result.csv"
		if targetView.Filter.ErrorsOnly {
			name = "regsearch-errors.csv"
		}
		ws.saveDiagnosticFileTo(win, name, data)
	})
	csvBtn.Importance = widget.HighImportance
	csvBtn.Disable()

	mdBtn = widget.NewButton("导出报告 MD", func() {
		if !hasSnap {
			return
		}
		targetView, _ := activeTargetView()
		data := regsearch.ExportMarkdownReport(snap, targetView)
		ws.saveDiagnosticFileTo(win, "regsearch-report.md", data)
	})
	mdBtn.Disable()

	saveSnapBtn = widget.NewButton("导出快照 JSON", func() {
		if !hasSnap {
			return
		}
		b, err := regsearch.EncodeSnapshot(snap)
		if err != nil {
			dialog.ShowError(err, win)
			return
		}
		ws.saveDiagnosticFileTo(win, "regsearch-snapshot.json", b)
	})
	saveSnapBtn.Disable()

	copyBtn = widget.NewButton("复制结果", func() {
		if !hasSnap {
			return
		}
		targetView, cnt := activeTargetView()
		txt := regsearch.FormatClipboardText(targetView)
		if ws.app != nil && ws.app.Clipboard() != nil {
			ws.app.Clipboard().SetContent(txt)
			statusLabel.SetText(fmt.Sprintf("已复制 %d 条结果到剪贴板（可直接粘贴至 Excel 或工单）。", cnt))
		}
	})
	copyBtn.Disable()

	loadSnapBtn = widget.NewButton("打开快照…", func() {
		showFileOpen(win, "打开寄存器搜索快照 JSON", []string{".json"}, func(f fyne.URIReadCloser, err error) {
			if err != nil {
				dialog.ShowError(err, win)
				return
			}
			if f == nil || closed || ws.closed {
				if f != nil {
					_ = f.Close()
				}
				return
			}
			defer f.Close()
			data, rerr := io.ReadAll(io.LimitReader(f, regsearch.MaxSnapshotBytes+1))
			if rerr != nil {
				dialog.ShowError(rerr, win)
				return
			}
			if len(data) > regsearch.MaxSnapshotBytes {
				dialog.ShowError(errors.New("搜索快照超过 64 MiB 上限"), win)
				return
			}
			var loaded regsearch.Snapshot
			if jerr := json.Unmarshal(data, &loaded); jerr != nil || loaded.Version != regsearch.SnapshotVersion {
				dialog.ShowError(errors.New("无效的寄存器搜索快照文件"), win)
				return
			}
			undoSnap = nil
			snap = loaded
			hasSnap = true
			checkedKeys = make(map[string]bool)
			syncDynamicFilterDropdowns()
			refreshList()
			setRunning(false)
		})
	})

	preset200 := widget.NewButton("0:200", func() { rangeMode.SetSelected("分段搜索"); rangeEntry.SetText("0:200") })
	preset2000 := widget.NewButton("0:2000", func() { rangeMode.SetSelected("分段搜索"); rangeEntry.SetText("0:2000") })
	fullPoints := func(strategy string) {
		rangeMode.SetSelected("全量搜索 (0–65535)")
		strategySel.SetSelected(strategy)
		for _, chk := range []*widget.Check{chkFC01, chkFC02, chkFC03, chkFC04} {
			chk.SetChecked(true)
		}
		syncingFilters = true
		for _, e := range []*widget.Entry{valEntry, hexEntry, strEntry, minValEntry, maxValEntry, keywordEntry} {
			e.SetText("")
		}
		filterSel.SetSelected("全部可用")
		slaveFilterSel.SetSelected("全部站号")
		areaFilterSel.SetSelected("全部区域")
		syncingFilters = false
		refreshList()
	}
	presetFull := widget.NewButton("全量点位", func() { fullPoints("精确全量（较慢）") })
	presetFast := widget.NewButton("无点表快搜", func() { fullPoints("快速探查（可能漏点）") })

	advContent := container.NewVBox(
		container.NewBorder(nil, nil, widget.NewLabel("寻点单次超时 ms"), nil, responseTimeout),
		container.NewGridWithColumns(4,
			widget.NewLabel("目标数值"), valEntry,
			widget.NewLabel("容差 (±)"), tolEntry,
		),
		container.NewGridWithColumns(4,
			widget.NewLabel("Hex 字节"), hexEntry,
			widget.NewLabel("ASCII 文本"), strEntry,
		),
		container.NewGridWithColumns(4,
			widget.NewLabel("阶段1试探地址"), probeAddrEntry,
			tryScalesChk, widget.NewLabel(""),
		),
		container.NewGridWithColumns(4,
			widget.NewLabel("单批寄存器数 (1–125)"), chunkEntry,
			widget.NewLabel("请求间隔 (ms)"), delayEntry,
		),
	)
	advAccordion := widget.NewAccordion(widget.NewAccordionItem("高级匹配与链路参数（数值 / Hex / 文本 / 批量 / 节流）", advContent))

	stageBox := container.NewVBox(
		container.NewGridWithColumns(4,
			widget.NewLabel("发现方式"), stageMode,
			widget.NewLabel("指定站号"), slavesEntry,
		),
		container.NewGridWithColumns(6,
			widget.NewLabel("起始站号"), fromEntry,
			widget.NewLabel("结束站号"), toEntry,
			widget.NewLabel("站号超时ms"), slaveTmoEntry,
		),
		container.NewBorder(nil, nil,
			container.NewHBox(widget.NewLabel("搜索范围"), rangeMode),
			container.NewHBox(strategySel, preset200, preset2000, presetFast, presetFull),
			rangeEntry,
		),
		container.NewBorder(nil, nil,
			container.NewHBox(widget.NewLabel("数据区"), chkFC03, chkFC04, chkFC01, chkFC02),
			container.NewHBox(scanSlavesBtn, startBtn, stopBtn, resumeBtn, loadSnapBtn),
		),
		fieldRow,
		advAccordion,
		prog,
		statusLabel,
		slavePickWrap,
	)

	filterRow1 := container.NewBorder(nil, nil,
		container.NewHBox(
			widget.NewLabel("筛选"), filterSel,
			slaveFilterSel, areaFilterSel,
			widget.NewLabel("排序"), sortSel, sortDirBtn,
		),
		container.NewHBox(selectAllBtn, clearSelBtn, countBadge),
		keywordEntry,
	)
	filterRow2 := container.NewGridWithColumns(6,
		widget.NewLabel("数值下限"), minValEntry,
		widget.NewLabel("数值上限"), maxValEntry,
		widget.NewLabel("反馈等待 ms"), feedbackDelay,
	)

	actionsBar := container.NewBorder(nil, nil,
		container.NewHBox(widget.NewButton("AI 寻点", func() {
			if ws.ai != nil && ws.ai.busy {
				return
			}
			ws.openAIFrom(aiTarget{}, nil)
			if ws.ai != nil {
				ws.ai.question.SetText("没有点表。请从本地搜索结果查找变化地址和翻转位，复核候选寄存器。现场仪表值和容差为：")
			}
		}), openWinBtn, batchWinBtn, importPointsBtn),
		container.NewHBox(widget.NewLabel("导出："), csvBtn, mdBtn, saveSnapBtn, copyBtn),
	)
	bottomArea := container.NewVBox(decodeCard, widget.NewSeparator(), actionsBar)
	body := container.NewBorder(
		container.NewVBox(stageBox, widget.NewSeparator(), filterRow1, filterRow2),
		bottomArea,
		nil, nil,
		tbl,
	)

	tool := &regSearchTool{
		ws:           ws,
		win:          win,
		applyPresets: applyPresetSlaves,
		stopActive: func() {
			if cancelRun != nil {
				cancelRun()
			}
		},
	}
	tool.snapshot = func() regsearch.Snapshot {
		if !hasSnap || closed {
			return regsearch.Snapshot{}
		}
		return snap
	}
	ws.regSearch = tool
	win.SetContent(body)
	ws.showTool(win, "regsearch", fyne.NewSize(1200, 820), func() {
		closed = true
		if cancelRun != nil {
			cancelRun()
		}
		if ws.regSearch == tool {
			ws.regSearch = nil
		}
	})
}

func dataTypeToKind(dt modbus.DataType) valueKind {
	switch dt {
	case modbus.TypeInt16:
		return kindSigned
	case modbus.TypeUint16:
		return kindUnsigned
	case modbus.TypeInt32:
		return kindInt32
	case modbus.TypeUint32:
		return kindUint32
	case modbus.TypeFloat32:
		return kindFloat32
	case modbus.TypeInt64:
		return kindInt64
	case modbus.TypeUint64:
		return kindUint64
	case modbus.TypeFloat64:
		return kindFloat64
	case modbus.DataType("STRING"):
		return kindASCII
	case modbus.DataType("HEX"):
		return kindHex
	default:
		return kindUnsigned
	}
}
