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
	"modbus-ai-studio/internal/regsearch"
	"modbus-ai-studio/internal/slavescan"
)

type regSearchRow struct {
	cols  [7]string
	cand  *regsearch.Candidate
	entry *regsearch.RegisterEntry
}

// openRegSearchDialog opens the two-stage "搜索站号与寄存器" wizard:
// Stage 1 discovers online Slave IDs (or uses presetSlaves), Stage 2 scans segmented or full (0–65535)
// ranges strictly read-only, filters results locally (zero bus traffic), and exports CSV / Markdown / JSON / Clipboard.
func (ws *Workspace) openRegSearchDialog(presetSlaves ...byte) {
	if ws.rejectWhileProbing("搜索寄存器") {
		return
	}
	if ws.scanRunning {
		dialog.ShowError(errors.New("正在执行站号或寄存器搜索，请等待结束或先停止"), ws.win)
		return
	}

	stageMode := widget.NewSelect([]string{"先搜站号再搜寄存器", "直接搜索指定站号"}, nil)
	fromEntry := intEntry(1)
	toEntry := intEntry(247)
	slaveTmoEntry := intEntry(200)
	probeAddrEntry := widget.NewEntry()
	probeAddrEntry.SetPlaceHolder("可选：阶段1优先试探地址，如 40101")
	slavesEntry := widget.NewEntry()
	slavesEntry.SetPlaceHolder("例如 1, 2, 5")
	if len(presetSlaves) > 0 {
		parts := make([]string, len(presetSlaves))
		for i, id := range presetSlaves {
			parts[i] = strconv.Itoa(int(id))
		}
		slavesEntry.SetText(strings.Join(parts, ", "))
		stageMode.SetSelected("直接搜索指定站号")
	} else {
		slavesEntry.SetText(strconv.Itoa(ws.firstSlave()))
		stageMode.SetSelected("先搜站号再搜寄存器")
	}

	rangeMode := widget.NewSelect([]string{"分段搜索", "全量搜索 (0–65535)"}, nil)
	rangeMode.SetSelected("分段搜索")
	rangeEntry := widget.NewEntry()
	rangeEntry.SetText("0:2000")
	rangeEntry.SetPlaceHolder("如 40001:200, 41001:100 或 0-1999")
	strategySel := widget.NewSelect([]string{"快速跃迁（推荐）", "精确全量（不漏点，较慢）"}, nil)
	strategySel.SetSelected("快速跃迁（推荐）")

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
	chkFC03.SetChecked(true)
	chkFC04 := widget.NewCheck("FC04 输入(3x)", nil)
	chkFC04.SetChecked(true)
	chkFC01 := widget.NewCheck("FC01 线圈(0x)", nil)
	chkFC02 := widget.NewCheck("FC02 离散(1x)", nil)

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
	chunkEntry := intEntry(regsearch.DefaultChunkRegs)
	delayEntry := intEntry(0)

	statusLabel := widget.NewLabel("仅执行只读 FC01–04 扫描；搜索完成后可本地零发包筛选“可用 / 非 0”并导出 CSV、Markdown 报告或快照。")
	statusLabel.Wrapping = fyne.TextWrapWord
	slavesLabel := widget.NewLabel("")
	slavesLabel.Wrapping = fyne.TextWrapWord
	slavesLabel.Hide()
	prog := widget.NewProgressBar()
	prog.Min, prog.Max = 0, 1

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
	filterSel.SetSelected("可用且非 0")
	keywordEntry := widget.NewEntry()
	keywordEntry.SetPlaceHolder("按地址、值、Hex、站号即时筛选（零发包）…")
	countBadge := widget.NewLabel("0 项")

	var (
		hasSnap     bool
		snap        regsearch.Snapshot
		currentView regsearch.FilterView
		rows        []regSearchRow
		headers     = [7]string{"站号", "区域", "地址", "类型 / 字节序", "当前值", "Hex", "标记"}
		selectedRow = -1
		closed      bool
		cancelRun   context.CancelFunc
	)

	tbl := widget.NewTable(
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
			lbl.SetText(rows[id.Row].cols[id.Col])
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
	colWidths := [7]float32{58, 52, 92, 132, 150, 128, 180}
	for i, w := range colWidths {
		tbl.SetColumnWidth(i, w)
	}
	tbl.OnSelected = func(id widget.TableCellID) {
		if id.Row >= 0 && id.Row < len(rows) {
			selectedRow = id.Row
		}
	}
	tbl.OnUnselected = func(widget.TableCellID) { selectedRow = -1 }

	var startBtn, stopBtn, refineBtn, openWinBtn, csvBtn, mdBtn, saveSnapBtn, copyBtn, loadSnapBtn *widget.Button

	refreshList := func() {
		rows = nil
		selectedRow = -1
		tbl.UnselectAll()
		if !hasSnap {
			countBadge.SetText("0 项")
			slavesLabel.Hide()
			tbl.Refresh()
			return
		}
		if len(snap.SlaveHits) > 0 {
			parts := make([]string, 0, len(snap.SlaveHits))
			for _, h := range snap.SlaveHits {
				parts = append(parts, fmt.Sprintf("Slave %d (%.1fms)", h.Slave, h.RTTMS))
			}
			slavesLabel.SetText("阶段 1 发现站号：" + strings.Join(parts, "、"))
			slavesLabel.Show()
		} else {
			slavesLabel.Hide()
		}

		preset := filterMap[filterSel.Selected]
		f, err := regsearch.FilterFromPreset(preset)
		if err != nil {
			f = regsearch.FilterSpec{Preset: "nonzero", Usable: true, NonZero: true}
		}
		f.Text = strings.TrimSpace(keywordEntry.Text)
		currentView = regsearch.FilterSnapshot(snap, f)

		if f.ErrorsOnly {
			headers = [7]string{"站号", "区域", "地址区间", "数量", "状态", "异常码", "说明"}
			for _, sp := range currentView.Spans {
				exc := "—"
				if sp.ExcCode != 0 {
					exc = fmt.Sprintf("0x%02X", sp.ExcCode)
				}
				rows = append(rows, regSearchRow{
					cols: [7]string{
						strconv.Itoa(int(sp.Slave)),
						sp.AreaName,
						sp.RefSpan,
						strconv.Itoa(sp.Count),
						string(sp.State),
						exc,
						fmt.Sprintf("起始偏移 %d", sp.Start),
					},
				})
			}
		} else if len(currentView.Candidates) > 0 {
			headers = [7]string{"站号", "区域", "地址", "类型 / 字节序", "当前值", "Hex", "标记"}
			for i := range currentView.Candidates {
				c := &currentView.Candidates[i]
				tag := ""
				if c.Changed {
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
			headers = [7]string{"站号", "区域", "地址", "类型", "原始值", "Hex", "标记"}
			for i := range currentView.Entries {
				e := &currentView.Entries[i]
				tag := ""
				if e.Changed {
					tag = "变化"
				} else if e.BatchOnly && e.Zero {
					tag = "批量全0"
				}
				dt := "UINT16"
				if e.Area == modbus.AreaCoils || e.Area == modbus.AreaDiscreteInputs {
					dt = "BOOL"
				}
				rows = append(rows, regSearchRow{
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
		countBadge.SetText(fmt.Sprintf("%d 项", len(rows)))
		statusLabel.SetText(fmt.Sprintf("已扫描站号 %d · 请求 %d · 可用 %d（非0 %d / 全0 %d）· 异常段 %d · 当前筛选[%s]：%d 项",
			snap.Summary.SlavesScanned, snap.Summary.Requests, snap.Summary.ReadableEntries,
			snap.Summary.NonZeroEntries, snap.Summary.ZeroEntries, snap.Summary.ErrorSpans,
			filterSel.Selected, len(rows)))
		tbl.Refresh()
	}

	setRunning := func(running bool) {
		if running {
			startBtn.Disable()
			refineBtn.Disable()
			loadSnapBtn.Disable()
			stopBtn.Enable()
		} else {
			startBtn.Enable()
			stopBtn.Disable()
			loadSnapBtn.Enable()
			if hasSnap {
				refineBtn.Enable()
				openWinBtn.Enable()
				csvBtn.Enable()
				mdBtn.Enable()
				saveSnapBtn.Enable()
				copyBtn.Enable()
			} else {
				refineBtn.Disable()
				openWinBtn.Disable()
				csvBtn.Disable()
				mdBtn.Disable()
				saveSnapBtn.Disable()
				copyBtn.Disable()
			}
		}
	}

	filterSel.OnChanged = func(string) { refreshList() }
	keywordEntry.OnChanged = func(string) { refreshList() }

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

	startBtn = widget.NewButton("开始搜索", func() {
		if ws.rejectWhileProbing("搜索寄存器") || ws.scanRunning || ws.closed {
			return
		}
		s := ws.session
		if s == nil || s.client == nil {
			dialog.ShowError(errors.New("请先连接设备后再在线搜索"), ws.win)
			return
		}
		areas := selectedAreas()
		if len(areas) == 0 {
			dialog.ShowError(errors.New("请至少勾选一个数据区（FC01–04）"), ws.win)
			return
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
				dialog.ShowError(err, ws.win)
				return
			}
			spec.Ranges = rngs
		}

		// Optional value / hex / string matching query.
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
			dialog.ShowError(errors.New("目标数值、Hex 字节与 ASCII 文本一次只能填一项"), ws.win)
			return
		}
		if valText != "" {
			v, err := strconv.ParseFloat(valText, 64)
			if err != nil {
				dialog.ShowError(fmt.Errorf("目标数值 %q 无效", valText), ws.win)
				return
			}
			tol, err := strconv.ParseFloat(strings.TrimSpace(tolEntry.Text), 64)
			if err != nil || tol < 0 {
				dialog.ShowError(errors.New("容差应为非负数字"), ws.win)
				return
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
					dialog.ShowError(fmt.Errorf("站号 %q 无效（应为 1–255）", raw), ws.win)
					return
				}
				ids = append(ids, byte(n))
			}
			if len(ids) == 0 {
				dialog.ShowError(errors.New("请填写至少一个站号（1–255）"), ws.win)
				return
			}
			dspec.Search.Slaves = ids
		} else {
			from, to := atoi(fromEntry), atoi(toEntry)
			stmo := time.Duration(atoi(slaveTmoEntry)) * time.Millisecond
			if err := slavescan.Validate(from, to, stmo); err != nil {
				dialog.ShowError(err, ws.win)
				return
			}
			dspec.AutoScanSlaves = true
			dspec.FromSlave = from
			dspec.ToSlave = to
			dspec.SlaveTimeout = stmo
			if pa := strings.TrimSpace(probeAddrEntry.Text); pa != "" {
				p, err := slavescan.ParseProbe(pa)
				if err != nil {
					dialog.ShowError(fmt.Errorf("试探地址 %s：%v", pa, err), ws.win)
					return
				}
				dspec.SlaveProbes = []slavescan.Probe{p}
			}
		}
		if err := dspec.Validate(); err != nil {
			dialog.ShowError(err, ws.win)
			return
		}

		ctx, cancel := context.WithCancel(s.ctx)
		cancelRun = cancel
		ws.scanRunning = true
		for _, w := range ws.windows {
			w.refreshState()
		}
		prog.SetValue(0)
		statusLabel.SetText("正在等待当前读取窗口完成在途请求…")
		setRunning(true)

		go func() {
			ws.pollGate.Lock()
			var (
				res regsearch.Snapshot
				err error
				ran bool
			)
			if ctx.Err() == nil {
				ran = true
				var (
					progMu      sync.Mutex
					latestProg  regsearch.Progress
					progPending atomic.Bool
				)
				res, err = regsearch.Discover(ctx, s.client, dspec, func(p regsearch.Progress) {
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
						statusLabel.SetText(fmt.Sprintf("[%s] Slave %d 偏移 %d · 可用 %d（非0 %d）· 请求 %d %s",
							cur.Stage, cur.Slave, cur.Offset, cur.Hits, cur.NonZero, cur.Requests, cur.Note))
					})
				})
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
				if ran && (err == nil || res.Summary.ReadableEntries > 0 || len(res.SlaveHits) > 0) {
					hasSnap = true
					snap = res
					prog.SetValue(1)
					refreshList()
				} else if !ran {
					statusLabel.SetText("已取消本次搜索。")
				}
				setRunning(false)
				if err != nil {
					if errors.Is(err, modbus.ErrConnection) {
						dialog.ShowError(fmt.Errorf("搜索中途连接断开（已保留已完成结果）：%w", err), ws.win)
					} else {
						dialog.ShowError(fmt.Errorf("搜索失败：%w", err), ws.win)
					}
				}
			})
		}()
	})
	startBtn.Importance = widget.HighImportance

	stopBtn = widget.NewButton("停止", func() {
		if cancelRun != nil {
			cancelRun()
		}
	})
	stopBtn.Disable()

	refineBtn = widget.NewButton("二次筛选…", func() {
		if !hasSnap || ws.scanRunning || ws.closed {
			return
		}
		s := ws.session
		if s == nil || s.client == nil {
			dialog.ShowError(errors.New("请先连接设备后再执行二次筛选"), ws.win)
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
					dialog.ShowError(errors.New("请填写有效的新目标值"), ws.win)
					return
				}
				tol, err := strconv.ParseFloat(strings.TrimSpace(newTol.Text), 64)
				if err != nil || tol < 0 {
					dialog.ShowError(errors.New("容差应为非负数字"), ws.win)
					return
				}
				rspec.Target, rspec.Tolerance = v, tol
			}
			if err := regsearch.ValidateRefineSpec(rspec); err != nil {
				dialog.ShowError(err, ws.win)
				return
			}
			ctx, cancel := context.WithCancel(s.ctx)
			cancelRun = cancel
			ws.scanRunning = true
			for _, w := range ws.windows {
				w.refreshState()
			}
			setRunning(true)
			prevSnap := snap
			go func() {
				ws.pollGate.Lock()
				var (
					res regsearch.Snapshot
					err error
					ran bool
				)
				if ctx.Err() == nil {
					ran = true
					res, err = regsearch.Refine(ctx, s.client, prevSnap, rspec, nil)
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
						snap = res
						hasSnap = true
						if filterSel.Selected != "全部可用" {
							filterSel.SetSelected("全部可用")
						} else {
							refreshList()
						}
					} else {
						statusLabel.SetText("二次筛选未完成，已保留原搜索快照。")
					}
					setRunning(false)
					if err != nil {
						if errors.Is(err, modbus.ErrConnection) {
							dialog.ShowError(fmt.Errorf("二次筛选中途连接断开（已保留原快照）：%w", err), ws.win)
						} else {
							dialog.ShowError(fmt.Errorf("二次筛选失败（已保留原快照）：%w", err), ws.win)
						}
					}
				})
			}()
		}, ws.win)
	})
	refineBtn.Disable()

	openWinBtn = widget.NewButton("新建读取窗口", func() {
		if len(rows) == 0 {
			dialog.ShowInformation("新建读取窗口", "当前筛选结果为空。", ws.win)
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
			dialog.ShowInformation("新建读取窗口", "请先切换到“可用”或“非 0”视图选择可读寄存器。", ws.win)
			return
		}
		w := ws.addWindow(d)
		ws.setCurrent(w)
	})
	openWinBtn.Disable()

	csvBtn = widget.NewButton("导出结果 CSV", func() {
		if !hasSnap {
			return
		}
		data, err := regsearch.ExportDraftCSV(currentView)
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		name := "regsearch-result.csv"
		if currentView.Filter.ErrorsOnly {
			name = "regsearch-errors.csv"
		}
		ws.saveDiagnosticFile(name, data)
	})
	csvBtn.Importance = widget.HighImportance
	csvBtn.Disable()

	mdBtn = widget.NewButton("导出报告 MD", func() {
		if !hasSnap {
			return
		}
		data := regsearch.ExportMarkdownReport(snap, currentView)
		ws.saveDiagnosticFile("regsearch-report.md", data)
	})
	mdBtn.Disable()

	saveSnapBtn = widget.NewButton("导出快照 JSON", func() {
		if !hasSnap {
			return
		}
		b, err := json.MarshalIndent(snap, "", "  ")
		if err != nil {
			dialog.ShowError(err, ws.win)
			return
		}
		ws.saveDiagnosticFile("regsearch-snapshot.json", append(b, '\n'))
	})
	saveSnapBtn.Disable()

	copyBtn = widget.NewButton("复制结果", func() {
		if !hasSnap {
			return
		}
		txt := regsearch.FormatClipboardText(currentView)
		if ws.app != nil && ws.app.Clipboard() != nil {
			ws.app.Clipboard().SetContent(txt)
			statusLabel.SetText(fmt.Sprintf("已复制当前筛选的 %d 条结果到剪贴板（可直接粘贴至 Excel 或工单）。", len(rows)))
		}
	})
	copyBtn.Disable()

	loadSnapBtn = widget.NewButton("打开快照…", func() {
		showFileOpen(ws.win, "打开寄存器搜索快照 JSON", []string{".json"}, func(f fyne.URIReadCloser, err error) {
			if err != nil {
				dialog.ShowError(err, ws.win)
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
				dialog.ShowError(rerr, ws.win)
				return
			}
			if len(data) > regsearch.MaxSnapshotBytes {
				dialog.ShowError(errors.New("搜索快照超过 16 MiB 上限"), ws.win)
				return
			}
			var loaded regsearch.Snapshot
			if jerr := json.Unmarshal(data, &loaded); jerr != nil || loaded.Version != regsearch.SnapshotVersion {
				dialog.ShowError(errors.New("无效的寄存器搜索快照文件"), ws.win)
				return
			}
			snap = loaded
			hasSnap = true
			refreshList()
			setRunning(false)
		})
	})

	// Quick range preset buttons for common site workflows.
	preset200 := widget.NewButton("0:200", func() { rangeMode.SetSelected("分段搜索"); rangeEntry.SetText("0:200") })
	preset2000 := widget.NewButton("0:2000", func() { rangeMode.SetSelected("分段搜索"); rangeEntry.SetText("0:2000") })
	presetFull := widget.NewButton("全量", func() { rangeMode.SetSelected("全量搜索 (0–65535)") })

	advContent := container.NewVBox(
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
			container.NewHBox(strategySel, preset200, preset2000, presetFull),
			rangeEntry,
		),
		container.NewBorder(nil, nil,
			container.NewHBox(widget.NewLabel("数据区"), chkFC03, chkFC04, chkFC01, chkFC02),
			container.NewHBox(startBtn, stopBtn, refineBtn, loadSnapBtn),
		),
		advAccordion,
		prog,
		statusLabel,
		slavesLabel,
	)

	filterBar := container.NewBorder(nil, nil,
		container.NewHBox(widget.NewLabel("结果筛选"), filterSel),
		countBadge,
		keywordEntry,
	)
	actionsBar := container.NewBorder(nil, nil,
		openWinBtn,
		container.NewHBox(widget.NewLabel("导出："), csvBtn, mdBtn, saveSnapBtn, copyBtn),
	)
	body := container.NewBorder(
		container.NewVBox(stageBox, widget.NewSeparator(), filterBar),
		actionsBar,
		nil, nil,
		tbl,
	)

	d := dialog.NewCustom("搜索站号与寄存器（只读）", "关闭", body, ws.win)
	d.SetOnClosed(func() {
		closed = true
		if cancelRun != nil {
			cancelRun()
		}
	})
	size := ws.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(1040, size.Width*0.96), min(720, size.Height*0.94)))
	d.Show()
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
