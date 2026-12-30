// Package ui 是 Fyne 桌面界面：连接栏、Modbus Poll 式读取窗口、通信报文、报文 / 寄存器解析、
// 自定义请求和写入验证。每个主窗口是一个独立的工作区（连接、读取窗口、报文互不影响），
// 可以同时开多个主窗口调试多台设备。界面只负责输入、展示和交互，协议全部交给 internal/modbus。
//
// 文件分工：
//
//	app.go        主窗口：布局、菜单、状态栏、后台刷新
//	conn.go       连接：协议、会话、连接 / 断开 / 重连、协议识别、串口占用
//	link.go       连接保持：断开后自动重连，按断开时机分析原因
//	tiles.go      读取窗口的增删、当前窗口、换热站示例、“窗口”菜单
//	mdi.go        读取窗口的多文档区域（Modbus Poll 的 MDI）：子窗口层叠、拖动、改大小、最大化、平铺
//	readdef.go    读取定义：类型、列规则、定义对话框
//	readwin.go    读取窗口：表格、轮询、显示值、错误行
//	readbar.go    读取窗口的控制条（功能码、格式、字节序、原始值）和当前窗口边框
//	diagnose.go   错误自动分析和一键处理
//	write.go      写入对话框和写入验证报告
//	readonly.go   只读模式
//	traffic.go    通信报文列表
//	faultlog.go   故障日志列表和原始报文关联
//	inspector.go  解析面板（寄存器多种解读、报文逐字段）
//	decode*.go    报文逐字段解析
//	readmenu.go   读取窗口数据表的键盘操作（方向键、Enter、Ctrl+C）和右键菜单
//	reqtool.go    自定义请求窗口
//	typetool.go   功能码 / 数据类型 / 字节序调试窗口：各字节序并排解读、探测功能码、应用到读取窗口
//	scan.go       总线工具：从站扫描、串口参数扫描、诊断计数器
//	registerprobe.go         寄存器检测执行流程与轮询暂停恢复
//	registerprobe_panel.go   底部「检测寄存器」标签页（参数、进度与结果展示）
//	registerprobe_scan.go    读取窗口发起的范围检测入口
//	registerprobe_result.go  检测结果按钮组装、复制和应用读取范围
//	points.go     点表，解析 CSV / xlsx 点表和平台导出的设备属性表
//	xlsx.go       读取 xlsx 单元格（导入点表用）
//	workspace.go  工作区文件、最近打开、导入点表
//	history.go    报文记录（SQLite）和历史报文窗口
//	update.go     检查更新、下载安装（“帮助”菜单和启动时自动检查）
//	format.go     数值、地址、报文的显示格式
//	widgets.go    通用界面部件
package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/assets/icon"
	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/diagnose"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

// uiMu 串行化后台 goroutine 发起的界面更新。正式驱动本来就在主线程依次执行 fyne.Do；
// 测试驱动会在调用方 goroutine 直接执行，不加锁时无界面测试和截图会偶发数据竞争。
var uiMu sync.Mutex

func uiDo(fn func()) {
	fyne.Do(func() {
		uiMu.Lock()
		defer uiMu.Unlock()
		fn()
	})
}

// Workspace 是一个主窗口：一条连接、若干读取窗口、通信报文和解析面板。
type Workspace struct {
	Version        string
	packetFontSize int // captured when the workspace opens

	app           fyne.App
	win           fyne.Window
	no            int
	desktop       *Desktop
	lastSnapshot  string
	snapshotError string

	proto          *widget.Select
	targetIP       *widget.Entry
	targetPort     *widget.Entry
	useSim         *widget.Check
	port           *widget.Select
	baud           *widget.SelectEntry
	frameFmt       *widget.Select // 数据位、校验位、停止位，例如 8N1
	timeoutE       *widget.Entry
	connBtn        *widget.Button
	connState      *widget.Label
	connBar        *connectionBar
	detectBn       *widget.Button
	tcpBox         *fyne.Container
	serBox         *fyne.Container
	bar            *fyne.Container
	pauseAllBtn    *widget.Button
	readOnlyCheck  *widget.Check
	strictUnitID   bool // applies to the next logical TCP connection
	strictUnitItem *fyne.MenuItem

	session      *session
	connecting   bool
	connErr      string // 上次连接失败的原因，重试时清空。
	probeRunning bool   // 检测及停止清理期间，同一工作区只允许一次检测
	scanRunning  bool   // 正在搜索站号，读取窗口显示“搜索站号中”
	// pollGate 读取窗口每次读取拿读锁；搜索站号拿写锁：等在途的读取结束、不再发新的，
	// 不能直接取消在途的读取，设备照样会回，迟到的应答会撞上搜索的请求
	pollGate       sync.RWMutex
	probeCancel    context.CancelFunc
	importTask     *pointImportTask
	importPreview  bool
	workspaceBusy  bool                     // 正在后台打开或保存工作区文件，同一时刻只做一件
	probeLog       atomic.Pointer[probeLog] // 正在进行的检测，收发回调把原始帧记进去
	recID          atomic.Int64             // 正在记录的会话 ID，收发回调里读；0 表示不记录
	points         pointTable               // 本窗口的点表，初始为空
	readOnly       bool                     // 只读模式，禁止一切写入（readonly.go）
	roItem         *fyne.MenuItem
	autoUpdItem    *fyne.MenuItem // “帮助 → 自动检查更新”，勾选状态随设置变化
	updates        updateState
	detailsItem    *fyne.MenuItem // “视图 → 通信报文与解析面板”
	detailsToggle  *widget.Button // always accessible, including when collapsed
	path           string         // 工作区文件，未保存时为空
	timeout        time.Duration
	windows        []*readWindow
	cur            *readWindow // 当前读取窗口（tiles.go 的 current），读取窗口的快捷键作用于它
	nextWin        int
	tiles          *fyne.Container // 读取窗口区：没有窗口时是新建提示，有窗口时是多文档区域
	mdi            *mdi            // 读取窗口的多文档区域（Modbus Poll 的 MDI，mdi.go）
	winMenu        *fyne.Menu      // “窗口”菜单，列出读取窗口
	traffic        *trafficPanel
	controlTraffic *trafficPanel
	controlTab     *container.TabItem
	inspect        *inspector
	log            *faultLog
	probePanel     *registerProbePanel
	diagStore      *diag.SnapshotStore
	diagPanel      *DiagnosticWorkbenchPanel
	highlight      *ChangeHighlightAdapter
	presets        *LayoutPresetController
	tabs           *container.AppTabs // 通信报文 / 日志 / 检测寄存器 / 诊断台
	mainSplit      *container.Split
	detailsSplit   *container.Split
	logTab         *container.TabItem
	probeTab       *container.TabItem
	diagTab        *container.TabItem
	ring           packetRing // 最近的收发，出错时取出原始报文记进日志
	status         *widget.Label
	stats          stats
	evidence       diagnose.Evidence
	tools          []fyne.Window  // 自定义请求等工具窗口，主窗口关闭时一起关闭
	trendWin       fyne.Window    // live or offline trend viewer, one per workspace
	trendRefresh   func()         // UI thread only
	historyWin     fyne.Window    // 打开着的历史报文窗口，只开一个
	requestWin     fyne.Window    // 打开着的自定义请求窗口，只开一个
	typeTool       *typeTool      // 打开着的功能码 / 数据类型 / 字节序调试窗口，只开一个
	regSearch      *regSearchTool // 打开着的搜索站号与寄存器独立窗口，只开一个
	ai             *aiTool
	done           chan struct{}
	closed         bool
	trayHidden     bool
	initialSize    fyne.Size
}

// Open 新建一个主窗口并显示。主窗口初始为空：没有读取窗口，也不自动连接。
// 换热站示例在“文件 → 示例与恢复 → 打开换热站示例”里。
func Open(app fyne.App, version string) *Workspace {
	return open(app, version, int(winSeq.Add(1)))
}

func open(app fyne.App, version string, no int) *Workspace {
	app.SetIcon(icon.Application())
	w := app.NewWindow("Modbus AI Studio " + version)
	w.SetIcon(icon.Application())
	want := preferredWindowSize(app)
	w.Resize(want)
	ws := newWorkspace(app, w, version, no)
	showDesktopWindow(w, want, fitWorkspaceSize)
	ws.initialSize = w.Canvas().Size()
	return ws
}

func newWorkspace(app fyne.App, win fyne.Window, version string, no int) *Workspace {
	ws := &Workspace{Version: version, app: app, win: win, no: no, timeout: time.Second, done: make(chan struct{}), points: pointTable{}, packetFontSize: packetTextSize(app)}
	ws.traffic = newTrafficPanel(ws)
	ws.traffic.setLiveClass(false)
	ws.controlTraffic = newTrafficPanel(ws)
	ws.controlTraffic.setLiveClass(true)
	ws.traffic.title.Hide()
	ws.controlTraffic.title.Hide()
	ws.inspect = newInspector(ws)
	ws.log = newFaultLog(app)
	ws.bindFaultLog(ws.log, ws.inspect, win)
	ws.status = widget.NewLabel("")
	ws.status.Truncation = fyne.TextTruncateEllipsis
	ws.tiles = container.NewStack()
	ws.mdi = newMDI(ws)
	ws.probePanel = newRegisterProbePanel(ws)
	ws.diagStore = diag.NewSnapshotStore(20)
	ws.highlight = NewChangeHighlightAdapter(
		diag.NewChangeTracker(diag.ChangeTrackerOptions{}),
		isDarkTheme(app),
		func([]diag.CellHighlightState) { ws.refreshVisibleTables() },
	)
	ws.diagPanel = ws.newDiagnosticWorkbenchPanel()
	win.SetContent(ws.layout())
	ws.setMenu()
	ws.refreshTitle()
	ws.relayout()
	if appStore != nil && no == 1 {
		if err := ws.restoreLatestSnapshot(); err != nil {
			dialog.ShowError(fmt.Errorf("恢复工作区失败，自动保存已暂停；请在调试菜单重试：%w", err), win)
		}
	}
	win.SetOnClosed(ws.shutdown)
	go ws.tick()
	ws.refreshStatus()
	return ws
}

// tick 每 100 ms 把收发记录刷到界面，每 500 ms 刷新状态栏。报文多时合并刷新，避免界面卡顿。
func (ws *Workspace) tick() {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	var pending atomic.Bool
	var nextStatus, nextPorts, nextSnapshot, nextHighlight time.Time
	for {
		select {
		case <-ws.done:
			return
		case <-t.C:
		}
		if !pending.CompareAndSwap(false, true) {
			continue
		}
		uiDo(func() {
			defer pending.Store(false)
			if ws.closed {
				return
			}
			now := time.Now()
			if appStore != nil && !now.Before(nextSnapshot) {
				nextSnapshot = now.Add(2 * time.Second)
				ws.saveSnapshot()
			}
			if !now.Before(nextStatus) {
				nextStatus = now.Add(500 * time.Millisecond)
				ws.pollUpdates(now)
				if !ws.trayHidden {
					ws.refreshStatus()
					if ws.trendRefresh != nil {
						ws.trendRefresh()
					}
				}
			}
			if ws.trayHidden {
				return
			}
			ws.refreshVisibleReads()
			if ws.highlight != nil && !now.Before(nextHighlight) {
				nextHighlight = now.Add(DefaultBatchFlushInterval)
				if ws.highlight.HasActiveHighlights() {
					ws.highlight.TickAt(now)
				}
			}
			if ws.detailsSplit.Visible() {
				if p := ws.activeTraffic(); p != nil {
					p.flush()
				}
			}
			if !now.Before(nextPorts) {
				nextPorts = now.Add(2 * time.Second)
				if ws.session == nil && ws.serialMode() {
					go func() {
						if list, err := transport.ListSerialPorts(); err == nil {
							uiDo(func() {
								if !ws.closed && ws.session == nil {
									ws.setPorts(list)
								}
							})
						}
					}()
				}
			}
		})
	}
}

func (ws *Workspace) refreshVisibleReads() {
	if ws.trayHidden {
		return
	}
	if ws.mdi.maxed {
		if w := ws.current(); w != nil {
			w.refreshIfDirty()
		}
		return
	}
	for _, w := range ws.windows {
		if w.inner.Visible() {
			w.refreshIfDirty()
		}
	}
}

func (ws *Workspace) shutdown() {
	if ws.closed {
		return
	}
	ws.stop()
	for _, t := range slices.Clone(ws.tools) { // 工具窗口关闭时会把自己从 ws.tools 里删掉
		t.Close()
	}
	if ws.desktop != nil {
		ws.desktop.forget(ws)
	}
}

// stop releases acquisition resources even after the native driver has stopped.
func (ws *Workspace) stop() {
	if ws.closed {
		return
	}
	ws.saveSnapshot()
	ws.closed = true
	if dismiss := ws.updates.dismiss; dismiss != nil {
		dismiss()
	}
	if ws.probeCancel != nil {
		ws.probeCancel()
	}
	if ws.importTask != nil {
		ws.importTask.cancel()
		ws.importTask = nil
	}
	if ws.ai != nil {
		ws.ai.cancelRequest()
	}
	ws.saveWindowSize()
	ws.saveConnPrefs()
	close(ws.done)
	for _, w := range ws.windows {
		w.halt()
	}
	if ws.session != nil {
		ws.recID.Store(0)
		ws.session.close()
		ws.session = nil
	}
}

func (ws *Workspace) layout() fyne.CanvasObject {
	ws.targetIP = widget.NewEntry()
	ws.targetIP.TextStyle = fyne.TextStyle{Monospace: true}
	ws.targetIP.SetPlaceHolder("192.168.1.10")
	ws.targetIP.SetText("127.0.0.1")
	ws.targetPort = widget.NewEntry()
	ws.targetPort.TextStyle = fyne.TextStyle{Monospace: true}
	ws.targetPort.SetPlaceHolder("502")
	ws.targetPort.SetText("502")
	ws.useSim = widget.NewCheck("内置模拟器", func(on bool) {
		ws.setNetworkInputsEnabled(!on && !ws.connecting && ws.session == nil)
		ws.updateDetectBtn()
	})
	simChoice := connectionParameter(ws.useSim)

	// 串口列表在切到 RTU 串口时和未连接期间每 2 s 自动刷新，插拔 USB 转 485 不用手动刷新
	ws.port = widget.NewSelect(nil, nil)
	ws.port.PlaceHolder = "选择串口"
	ws.baud = widget.NewSelectEntry([]string{"1200", "2400", "4800", "9600", "19200", "38400", "57600", "115200"})
	ws.baud.TextStyle = fyne.TextStyle{Monospace: true}
	ws.baud.SetText("9600")
	ws.frameFmt = widget.NewSelect(rtuFormats, nil)
	ws.frameFmt.SetSelected("8N1")
	ws.detectBn = widget.NewButtonWithIcon("识别", theme.SearchIcon(), ws.detectProtocol)

	ws.tcpBox = container.NewHBox(widget.NewLabel("IP"), fixed(152, connectionParameter(ws.targetIP)),
		widget.NewLabel("Port"), fixed(65, connectionParameter(ws.targetPort)))
	ws.serBox = container.NewHBox(widget.NewLabel("串口"), fixed(156, connectionParameter(ws.port)), widget.NewLabel("波特率"), fixed(100, connectionParameter(ws.baud)), fixed(72, connectionParameter(ws.frameFmt)))
	ws.serBox.Hide()
	ws.proto = widget.NewSelect(protoNames, func(s string) {
		if ws.serialMode() {
			formats := rtuFormats
			if protoModes[s].IsASCII() {
				formats = asciiFormats
			}
			ws.frameFmt.SetOptions(formats)
			if !slices.Contains(formats, ws.frameFmt.Selected) {
				ws.frameFmt.SetSelected(formats[0])
			}
			ws.useSim.Hide()
			list, _ := transport.ListSerialPorts()
			ws.setPorts(list)
		} else {
			ws.useSim.Show()
		}
		ws.updateDetectBtn()
		ws.refreshConnectionBar()
	})
	ws.proto.SetSelected(protoRTUTCP)

	ws.timeoutE = widget.NewEntry()
	ws.timeoutE.TextStyle = fyne.TextStyle{Monospace: true}
	ws.timeoutE.SetPlaceHolder("1000")
	ws.timeoutE.SetText("1000")
	ws.timeoutE.OnSubmitted = func(string) { ws.applyTimeoutEntry() }
	ws.connBtn = widget.NewButtonWithIcon("连接", theme.LoginIcon(), ws.toggleConnect)
	ws.connBtn.Importance = widget.HighImportance
	ws.connState = widget.NewLabelWithStyle("未连接", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	ws.restoreConnPrefs()
	ws.updateDetectBtn()
	ws.pauseAllBtn = widget.NewButtonWithIcon("全部暂停", theme.MediaPauseIcon(), func() {
		ws.pauseAll(!ws.allReadsPaused())
	})
	ws.readOnlyCheck = widget.NewCheck("只读模式", func(on bool) {
		if ws.readOnly != on {
			ws.setReadOnly(on)
		}
	})
	ws.refreshReadActions()

	parameters := ws.buildConnectionBar(simChoice)
	actions := container.New(flowLayout{},
		widget.NewButtonWithIcon("新建读取窗口", theme.ContentAddIcon(), func() {
			if !ws.dialogOpen() {
				ws.addReadWindow()
			}
		}),
		ws.pauseAllBtn,
		ws.readOnlyCheck, simChoice)
	for _, o := range actions.Objects {
		if b, ok := o.(*widget.Button); ok {
			b.Importance = widget.LowImportance
		}
	}
	actions.Objects[0].(*widget.Button).Importance = widget.HighImportance
	ws.bar = container.New(toolbarLayout{}, parameters, actions)

	ws.logTab = container.NewTabItemWithIcon("日志", theme.InfoIcon(), ws.log.root)
	ws.controlTab = container.NewTabItemWithIcon("控制报文", theme.MailSendIcon(), ws.controlTraffic.root)
	ws.probeTab = container.NewTabItemWithIcon("检测寄存器", theme.SearchIcon(), ws.probePanel.root)
	ws.diagTab = container.NewTabItemWithIcon("诊断台", theme.DocumentIcon(), ws.diagPanel.Object())
	ws.tabs = container.NewAppTabs(
		container.NewTabItemWithIcon("采集报文", theme.MailSendIcon(), ws.traffic.root),
		ws.controlTab, ws.logTab, ws.probeTab, ws.diagTab)
	ws.tabs.OnChanged = func(tab *container.TabItem) {
		ws.syncDiagnosticPanelActive()
		if tab == ws.probeTab {
			ws.probePanel.onSelected()
		} else if tab == ws.diagTab {
			ws.syncDiagnosticWorkbenchSelection(ws.current())
		}
		p := ws.activeTraffic()
		if p != nil {
			p.flush()
			if p.selected != nil {
				ws.inspect.showPacket(*p.selected)
				return
			}
		}
		// The shared inspector must not display a packet from the other tab.
		if ws.inspect.packet != nil || ws.inspect.event != nil {
			ws.inspect.clear()
		}
	}
	ws.log.onChange = func(n int) {
		ws.logTab.Text = "日志"
		if n > 0 {
			ws.logTab.Text = fmt.Sprintf("日志 (%d)", n)
		}
		ws.tabs.Refresh()
	}
	bottom := container.NewHSplit(ws.tabs, ws.inspect.root)
	bottom.Offset = 0.58
	if !ws.app.Preferences().BoolWithFallback(prefShowDetails, true) {
		bottom.Hide()
	}
	main := container.NewVSplit(ws.tiles, bottom)
	main.Offset = defaultReadShare
	ws.mainSplit, ws.detailsSplit = main, bottom
	ws.inspect.collapseIfEmpty()
	ws.detailsToggle = widget.NewButton("", func() {
		ws.setDetailsShown(!ws.detailsSplit.Visible())
	})
	ws.detailsToggle.Importance = widget.LowImportance
	ws.presets = NewWorkspaceLayoutPresetController(ws.mainSplit, ws.detailsSplit, ws.tabs, ws.diagTab, ws.diagPanel, func(spec LayoutPresetSpec) {
		ws.setDetailsShown(spec.DockVisible)
		if spec.DockVisible {
			ws.syncDiagnosticWorkbenchSelection(ws.current())
		}
		if ws.win.MainMenu() != nil {
			ws.setMenu()
		}
	})
	ws.syncDiagnosticPanelActive()
	ws.refreshDetailsToggle()
	footerRight := container.NewHBox(ws.presets.Toolbar(), ws.detailsToggle)
	footer := container.NewBorder(nil, nil, nil, footerRight, ws.status)
	return container.New(workspaceLayout{bar: ws.bar, details: bottom}, ws.bar, footer, main)
}

// setMenu 设置菜单和快捷键（macOS 用 ⌘，Windows、Linux 用 Ctrl）。Fyne 先按主菜单匹配快捷键，
// 焦点在输入框里也能用；“读取”菜单里定义、写入、暂停这几项作用于当前读取窗口。
// 不能用的组合：Ctrl+A / C / V / X / Z / Y 在 Windows、Linux 上被 Fyne 当成编辑快捷键，到不了菜单；
// ⌘H、⌘M、⌘Q 是 macOS 系统的。
func (ws *Workspace) setMenu() {
	key := func(it *fyne.MenuItem, k fyne.KeyName, shift bool) *fyne.MenuItem {
		mod := fyne.KeyModifierShortcutDefault
		if shift {
			mod |= fyne.KeyModifierShift
		}
		it.Shortcut = &desktop.CustomShortcut{KeyName: k, Modifier: mod}
		return it
	}
	item := fyne.NewMenuItem
	cur := func(fn func(*readWindow)) func() {
		return func() {
			if w := ws.current(); w != nil {
				fn(w)
			}
		}
	}
	// 会弹对话框的菜单项：已有对话框打开时不再弹。对话框只挡住窗口里的点击，macOS 的原生菜单和
	// 各平台的快捷键照样能用，不拦着就会一层层叠下去
	modal := func(fn func()) func() {
		return func() {
			if ws.dialogOpen() {
				return
			}
			fn()
		}
	}
	ws.roItem = item("只读模式（禁止写入）", func() { ws.setReadOnly(!ws.readOnly) })
	ws.strictUnitItem = item("严格校验 TCP Unit ID（下次连接生效）", func() { ws.setStrictUnitID(!ws.strictUnitID) })
	ws.strictUnitItem.Checked = ws.strictUnitID
	ws.autoUpdItem = item("自动检查更新", ws.toggleAutoUpdate)
	ws.autoUpdItem.Checked = autoUpdate(ws.app)
	ws.winMenu = fyne.NewMenu("窗口", ws.windowMenuItems()...)
	ws.win.SetMainMenu(fyne.NewMainMenu(
		fyne.NewMenu("文件",
			key(item("新建窗口", func() { ws.openNew() }), fyne.KeyN, false),
			key(item("打开工作区…", modal(ws.openWorkspace)), fyne.KeyO, false),
			key(item("保存工作区", modal(ws.saveWorkspace)), fyne.KeyS, false),
			key(item("工作区另存为…", modal(ws.saveWorkspaceAs)), fyne.KeyS, true),
			fyne.NewMenuItemSeparator(),
			menuGroup("示例与恢复",
				item("打开换热站示例", ws.loadDemo),
				item("重试恢复工作区…", modal(ws.retrySnapshotRecovery))),
			item("隐藏到后台", ws.hide),
			key(item("关闭窗口", ws.closeAfterSave), fyne.KeyW, false),
			fyne.NewMenuItemSeparator(),
			ws.quitMenuItem()),
		fyne.NewMenu("连接",
			key(item("连接 / 断开", ws.toggleConnect), fyne.KeyK, false),
			key(item("识别协议", modal(ws.detectProtocol)), fyne.KeyD, false),
			item("响应超时…", modal(ws.showResponseTimeout)),
			item("通信质量统计…", modal(ws.showCommunicationQuality)),
			menuGroup("站号与串口",
				item("搜索并切换读取站号…", modal(ws.scanSlavesDialog)),
				item("修改站号（Slave ID）…", modal(func() { ws.showSlaveDialog(ws.current()) })),
				item("扫描串口参数…", modal(ws.scanSerialDialog))),
			fyne.NewMenuItemSeparator(), ws.roItem, ws.strictUnitItem),
		fyne.NewMenu("读取",
			key(item("新建读取窗口", modal(ws.addReadWindow)), fyne.KeyT, false),
			key(item("读取定义…", modal(cur(ws.showDefinition))), fyne.KeyE, false),
			key(item("写入选中的值…", modal(cur(ws.showWrite))), fyne.KeyReturn, false),
			key(item("暂停 / 继续", cur(func(w *readWindow) { w.setPaused(!w.paused) })), fyne.KeyP, false),
			item("关闭读取窗口", cur(ws.removeWindow)),
			fyne.NewMenuItemSeparator(),
			key(item("导入点表…", modal(ws.importPoints)), fyne.KeyI, false),
			item("审核点表…", modal(ws.auditPoints)),
			menuGroup("格式与字节序",
				item("设置寄存器数据类型…", modal(cur(func(w *readWindow) { w.showRegisterFormat() }))),
				item("调整字节序…", modal(func() { ws.showPointOrderDialog(ws.current()) }))),
			menuGroup("趋势",
				item("选中测点实时趋势…", modal(cur(func(w *readWindow) { ws.openLiveTrend(w) }))),
				item("打开趋势历史文件…", modal(ws.openTrendArchive))),
			menuGroup("导出",
				item("导出点表模板…", modal(ws.exportPointTemplate)),
				item("导出到下游平台…", modal(ws.showExportCenter))),
			fyne.NewMenuItemSeparator(),
			key(item("全部暂停", func() { ws.pauseAll(true) }), fyne.KeyP, true),
			key(item("全部继续", func() { ws.pauseAll(false) }), fyne.KeyR, true)),
		fyne.NewMenu("调试",
			item("搜索站号与寄存器…", func() { ws.openRegSearchDialog() }),
			item("检测寄存器", ws.openRegisterProbe),
			item("AI 诊断助手…", ws.inspect.openAI),
			item("只读现场点检…", modal(ws.showChecklist)),
			fyne.NewMenuItemSeparator(),
			key(item("自定义请求…", ws.openRequestTool), fyne.KeyR, false),
			key(item("功能码 / 数据类型 / 字节序调试…", func() { ws.openTypeTool(ws.current()) }), fyne.KeyB, false),
			menuGroup("工作台",
				item("诊断工作台…", modal(ws.openDiagnosticWorkbench)),
				item("项目工作台…", modal(ws.openFieldProject))),
			menuGroup("轮询与诊断",
				item("智能轮询…", modal(ws.configureSmartPoll)),
				item("读取诊断计数器…", modal(ws.diagCountersDialog))),
			fyne.NewMenuItemSeparator(),
			key(item("历史报文…", modal(ws.openHistory)), fyne.KeyH, true),
			menuGroup("结果与文件",
				item("检测结果对比…", modal(ws.openProbeCompare)),
				item("保存的结果…", modal(ws.openStoredResults)),
				item("报文数据库所在文件夹", modal(func() { ws.openDatabase(ws.win, true) }))),
			key(item("清空通信报文", func() {
				if p := ws.activeTraffic(); p != nil {
					p.clear()
				}
			}), fyne.KeyL, false)),
		ws.winMenu,
		ws.viewMenu(),
		fyne.NewMenu("帮助",
			item("工具功能说明…", modal(ws.showToolGuide)),
			item("检查更新…", modal(func() { ws.checkUpdate(true) })),
			ws.autoUpdItem,
			fyne.NewMenuItemSeparator(),
			item("下载页面", func() { ws.openReleasePage("") })),
	))
}

// dialogOpen 表示主窗口上已经有对话框。弹对话框前先看它，不让对话框一层层叠起来：对话框只挡住主窗口里的
// 点击，菜单、快捷键和别的窗口（历史报文等）里的按钮照样能触发。
func (ws *Workspace) dialogOpen() bool { return ws.win.Canvas().Overlays().Top() != nil }

// openNew 新建一个主窗口，协议和目标沿用当前窗口，方便连同一网段的另一台设备。
func (ws *Workspace) openNew() *Workspace {
	var n *Workspace
	if ws.desktop != nil {
		n = ws.desktop.Open()
	} else {
		n = Open(ws.app, ws.Version)
	}
	n.proto.SetSelected(ws.proto.Selected)
	n.useSim.SetChecked(ws.useSim.Checked)
	n.targetIP.SetText(ws.targetIP.Text)
	n.targetPort.SetText(ws.targetPort.Text)
	n.timeoutE.SetText(ws.timeoutE.Text)
	n.baud.SetText(ws.baud.Text)
	n.frameFmt.SetSelected(ws.frameFmt.Selected)
	n.setReadOnly(ws.readOnly)
	n.setStrictUnitID(ws.strictUnitID)
	return n
}

// ---------- 读取窗口管理 ----------

// ---------- 连接 ----------

// activeTraffic selects the currently visible live packet tab. Logs remain separate.
func (ws *Workspace) activeTraffic() *trafficPanel {
	if ws.tabs == nil {
		return ws.traffic
	}
	switch ws.tabs.Selected() {
	case ws.controlTab:
		return ws.controlTraffic
	case ws.logTab, ws.probeTab, ws.diagTab:
		return nil
	default:
		return ws.traffic
	}
}

// OnPacket 接收全部收发记录，分发给通信报文、状态栏和诊断证据（Packet Recorder 的界面一侧）。
func (ws *Workspace) OnPacket(p modbus.Packet) {
	if p.Dir == modbus.DirRX && p.Status == modbus.StatusSuccess {
		ws.stats.rtt.Store(int64(p.RTT))
	}
	ws.evidence.Observe(p)
	ws.ring.push(p)
	if p.IsControl() {
		ws.controlTraffic.push(p)
	} else {
		ws.traffic.push(p)
	}
	if l := ws.probeLog.Load(); l != nil {
		l.Frame(p)
	}
}

func (ws *Workspace) refreshTitle() {
	title := "Modbus AI Studio " + ws.Version
	if ws.no > 1 {
		title += fmt.Sprintf(" · 窗口 %d", ws.no)
	}
	if ws.path != "" {
		title += " · " + filepath.Base(ws.path)
	}
	if s := ws.session; s != nil {
		title += " · " + modeName[s.mode] + " " + s.desc
	}
	ws.win.SetTitle(title)
	if ws.desktop != nil {
		ws.desktop.refreshTray()
	}
}

func (ws *Workspace) refreshStatus() {
	for _, w := range ws.windows {
		w.refreshState()
	}
	ws.mdi.refreshTabs() // 读取失败的窗口在标签上标红
	state, importance := ws.connectionState()
	if e := preferenceErrorText(); e != "" {
		state += " · 设置保存或读取失败：" + e
	}
	if ws.snapshotError != "" {
		state += " · 工作区保存失败：" + ws.snapshotError
	}
	if ws.connState != nil {
		ws.connState.Importance = importance
		ws.connState.SetText(state)
	}
	pts := ""
	if n := len(ws.points); n > 0 {
		pts = fmt.Sprintf(" · 点表 %d 点", n)
	}
	if ws.readOnly {
		pts += " · 只读模式"
	}
	if ws.session == nil {
		if ws.connErr != "" {
			state += "：" + ws.connErr
		}
		ws.status.SetText(fmt.Sprintf("%s · Modbus AI Studio %s · 窗口 %d%s%s", state, ws.Version, ws.no, pts, updateStatus()))
		return
	}
	rtt := "—"
	if v := ws.stats.rtt.Load(); v > 0 {
		rtt = formatRTT(time.Duration(v))
	}
	if ws.session.lost != nil {
		state = "连接断开"
	}
	text := fmt.Sprintf("%s%s · 轮询 %d · 有效响应 %d · 错误 %d", state,
		ws.session.linkStatus(), ws.stats.polls.Load(), ws.stats.ok.Load(), ws.stats.errs.Load())
	if n := ws.evidence.Late(); n > 0 {
		text += fmt.Sprintf(" · 晚到 %d", n)
	}
	if n := ws.evidence.Foreign(); n > 0 {
		text += fmt.Sprintf(" · 别的主站的响应 %d", n)
	}
	if r := currentRecorder(); r != nil {
		writeErr := r.LastWriteError()
		if r.Dropped.Load() > 0 || writeErr != nil {
			text += fmt.Sprintf(" · 报文记录异常 %d 条（队满 %d、关闭 %d、写入故障 %d、未提交 %d、结果待核对 %d）",
				r.Dropped.Load(), r.RejectedFull.Load(), r.RejectedClosed.Load(), r.RejectedWriteFailed.Load(),
				r.Uncommitted.Load(), r.OutcomeUnknown.Load())
			if writeErr != nil {
				text += " · " + writeErr.Error()
			}
		}
	}
	ws.status.SetText(text + " · 最近正常响应 " + rtt + pts + updateStatus())
}
