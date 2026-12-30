package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

// 菜单提供路径和顺序，说明只保存文字，不持有任何操作回调。
var toolDescriptions = map[string]string{
	"搜索站号与寄存器":                 "无点表时先点“仅搜站号”，勾选设备后扫描。现场操作前后用“增大”或“减小”筛选。遇到反馈延迟，可设置“反馈等待 ms”。中断后用“断点续扫”。重复验证候选地址后再使用。",
	"检测寄存器":                    "已知站号时，选择功能码和地址范围，检查哪些点可读。检测期间会暂停常规轮询。超时也可能是通信问题，不能据此认定地址无效。",
	"AI 诊断助手":                  "配置 AI 后输入故障现象，按需授权助手核对报文、日志和寄存器。写入需单独授权地址、数值和时限。没有 AI 时可手动搜索、检测和查看历史报文。",
	"只读现场点检":                   "等轮询成功后，检查当前或全部读取窗口的缓存，筛选掉线、越限、零值或死值。重新点检不会主动读设备。原“巡检”布局已改名为“主表”，切换布局不会执行点检。",
	"自定义请求":                    "需要单独复现一条请求时，填写站号、功能码和数据，发送后核对响应。写类请求可能改变设备状态，发送前请核实目标和值。",
	"功能码 / 数据类型 / 字节序调试":       "选中测点，对照不同功能码、数据类型和字节序的结果。数值异常时，先与现场已知值比较，再决定读取格式。",
	"诊断工作台":                    "查看诊断建议，或用“采样对比”筛选变化和异常点。采样对比使用缓存，可导出 CSV。",
	"项目工作台":                    "按项目保存当前读取窗口的快照，便于交接和复查。快照记录采集当时的值，查看实时状态请回到读取窗口。",
	"智能轮询":                     "当前窗口用 FC03 或 FC04 读取遇到非法地址 02 时，尝试拆成两段读取。两段可能存在采样时间差，超时不会触发拆分。",
	"读取诊断计数器":                  "向支持诊断功能的设备查询通信计数，排查报文错误。设备不支持时可能返回异常或超时。",
	"历史报文":                     "按时间和站号追查请求、响应及超时。可打开历史数据库文件，结合日志核对异常发生前后的操作。",
	"检测结果对比":                   "选择两次检测结果，核对可读地址范围的变化。比较前请确认两次的站号、功能码和范围一致。",
	"保存的结果":                    "查看以前保存的任务结果，按时间找到需要复查的记录。历史结果可能与设备当前状态不同。",
	"报文数据库所在文件夹":               "打开本机报文记录目录，便于备份或查找历史文件。分享前请检查其中的现场数据。",
	"清空通信报文":                   "清空当前报文面板的显示和缓存，方便观察下一轮请求。已保存的历史数据库仍保留。",
	"连接 / 断开":                  "选好协议和目标后建立连接，已启用的窗口会开始轮询。排查配置前可先断开。",
	"识别协议":                     "不确定通信方式时，向目标发起探测，根据响应选择协议。探测会产生通信流量。",
	"响应超时":                     "设置每次请求等待响应的时间。频繁出现晚到响应时适当调高，过长会拖慢离线设备的排查。",
	"通信质量统计":                   "查看当前连接会话的响应耗时和错误统计，判断超时是否集中出现。独立网络检测的请求不计入。",
	"搜索并切换读取站号":                "扫描在线设备，选择发现的站号供读取窗口使用。只想列出在线设备时，可用“搜索站号与寄存器”中的“仅搜站号”。",
	"修改站号（Slave ID）":           "已知目标站号时，修改读取窗口使用的 Slave ID。此操作不会改写设备自身的站号。",
	"扫描串口参数":                   "串口参数未知时，尝试不同波特率和校验方式，查找能收到响应的组合。扫描会占用串口并发送探测请求。",
	"只读模式（禁止写入）":               "现场排查时开启，阻止写入操作。轮询和搜索仍会向设备发送读取请求。",
	"严格校验 TCP Unit ID（下次连接生效）": "要求响应的 Unit ID 与请求一致，便于排查站号不符。部分网关会替换该字段，启用后需重新连接。",
	"新建读取窗口":                   "为另一段地址或站号单独配置轮询。窗口越多，总线负载可能越高。",
	"读取定义":                     "设置当前窗口的站号、功能码、起始地址、数量和轮询周期。读数错位时先核对地址基准。",
	"写入选中的值":                   "选中可写点后核对地址与数值。默认回读原地址，只写不回显的点可选“仅写入”或指定反馈寄存器。写入会改变设备状态，收到应答不代表动作已生效。",
	"暂停 / 继续":                  "暂停或恢复当前窗口的周期读取。暂停后表格保留上次读数，其他窗口仍可轮询。",
	"关闭读取窗口":                   "移除当前读取窗口并停止它的轮询。需要保留配置时请先保存工作区。",
	"导入点表":                     "选择点表文件，核对地址、类型和倍率后建立读取窗口。连接设备前先确认站号。",
	"审核点表":                     "离线检查当前点表的配置疑点。结合设备说明核对地址、数据类型和限值，审核不会自动修改点表。",
	"设置寄存器数据类型":                "选择寄存器，按点表设置整数或浮点等解码方式。多寄存器类型需要足够的连续地址。",
	"调整字节序":                    "现场值与读数不符时，核对高低字及字节排列。调整解码方式不会改写设备数据。",
	"选中测点实时趋势":                 "选中要观察的点，打开曲线对比变化时刻，排查波动和反馈延迟。",
	"打开趋势历史文件":                 "打开已保存的趋势记录，离线复查过去的波动和异常时间段。",
	"导出点表模板":                   "保存点表样例，按模板填写站号、地址和类型后再导入。",
	"导出到下游平台":                  "选择目标平台，检查字段映射后保存配置。导出本身不会连接设备，下游采集程序运行后会发起轮询。",
	"全部暂停":                     "暂停当前工作区所有读取窗口的轮询。表格读数将停止刷新。",
	"全部继续":                     "恢复当前工作区所有读取窗口的轮询。开始前请确认设备和总线负载。",
}

type toolGuideEntry struct{ group, path, description string }

func toolGuideEntries(main *fyne.MainMenu) []toolGuideEntry {
	var entries []toolGuideEntry
	var walk func(string, string, []*fyne.MenuItem)
	walk = func(group, path string, items []*fyne.MenuItem) {
		for _, item := range items {
			if item.IsSeparator {
				continue
			}
			name := strings.TrimSuffix(item.Label, "…")
			next := path + " → " + name
			if item.ChildMenu != nil {
				walk(group, next, item.ChildMenu.Items)
				continue
			}
			entries = append(entries, toolGuideEntry{group, next, toolDescriptions[name]})
		}
	}
	for _, group := range []string{"调试", "连接", "读取"} {
		for _, menu := range main.Items {
			if menu.Label == group {
				walk(group, group, menu.Items)
			}
		}
	}
	return entries
}

func (entry toolGuideEntry) matches(group, query string) bool {
	if group != "全部" && group != entry.group {
		return false
	}
	text := strings.ToLower(entry.path + " " + entry.description)
	for _, term := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return true
}

func (ws *Workspace) showToolGuide() {
	entries := toolGuideEntries(ws.win.MainMenu())
	search := widget.NewEntry()
	search.SetPlaceHolder("搜索名称或问题，如无点表、只写、巡检")
	group := widget.NewSelect([]string{"全部", "调试", "连接", "读取"}, nil)
	group.SetSelected("全部")
	count := widget.NewLabel("")
	cards := make([]fyne.CanvasObject, 0, len(entries))
	for _, entry := range entries {
		title := widget.NewLabelWithStyle(entry.path, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		title.Wrapping = fyne.TextWrapWord
		body := widget.NewLabel(entry.description)
		body.Wrapping = fyne.TextWrapWord
		cards = append(cards, container.NewVBox(title, body, widget.NewSeparator()))
	}
	rows := container.NewVBox()
	scroll := container.NewVScroll(rows)
	filter := func(string) {
		rows.Objects = rows.Objects[:0]
		for i, entry := range entries {
			if entry.matches(group.Selected, search.Text) {
				rows.Objects = append(rows.Objects, cards[i])
			}
		}
		if n := len(rows.Objects); n == 0 {
			count.SetText("没有匹配的工具，请换个关键词或选择“全部”。")
		} else {
			count.SetText(fmt.Sprintf("共 %d 项 · 查看说明不会向设备发送请求", n))
		}
		rows.Refresh()
		scroll.Refresh()
		scroll.ScrollToTop()
	}
	search.OnChanged = filter
	group.OnChanged = filter
	filter("")
	header := container.NewVBox(container.NewBorder(nil, nil, group, nil, search), count)
	d := dialog.NewCustom("工具功能说明", "关闭", container.NewBorder(header, nil, nil, nil, scroll), ws.win)
	size := ws.win.Canvas().Size()
	d.Resize(fyne.NewSize(min(740, size.Width*0.94), min(610, size.Height*0.92)))
	d.Show()
	ws.win.Canvas().Focus(search)
}
