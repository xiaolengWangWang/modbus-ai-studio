package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/regsearch"
	"modbus-ai-studio/internal/slavescan"
)

type discoverOutput struct {
	OK         bool                        `json:"ok"`
	Error      string                      `json:"error,omitempty"`
	Mode       string                      `json:"mode,omitempty"`
	Filter     string                      `json:"filter"`
	SlaveHits  []regsearch.SlaveHitSummary `json:"slaveHits,omitempty"`
	Summary    regsearch.Summary           `json:"summary"`
	Cursor     *regsearch.Cursor           `json:"cursor,omitempty"`
	Spans      []regsearch.AddressSpan     `json:"spans"`
	Entries    []regsearch.RegisterEntry   `json:"entries"`
	Candidates []regsearch.Candidate       `json:"candidates"`
	Saved      string                      `json:"saved,omitempty"`
	CSV        string                      `json:"csv,omitempty"`
	MD         string                      `json:"md,omitempty"`
}

func runDiscover(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	slavesArg := fs.String("slaves", "", "跳过站号搜索，直接扫描指定站号（逗号分隔，例如 1,2,5）")
	fromSlave := fs.Int("from", 1, "阶段 1 站号搜索起始（1–255）")
	toSlave := fs.Int("to", 247, "阶段 1 站号搜索结束（1–255）")
	probeAddr := fs.String("probe-addr", "", "阶段 1 额外试探地址（例如 40101）")
	areasArg := fs.String("areas", "3,4", "扫描数据区/功能码（逗号分隔：1/2/3/4 或 0x/1x/3x/4x）")
	rangeArg := fs.String("range", "0:2000", "分段搜索范围（逗号分隔，例如 40001:200,41001:100 或 0-1999）")
	fullMode := fs.Bool("full", false, "全量搜索 0–65535（覆盖已选站号与数据区）")
	strategyArg := fs.String("strategy", "", "全量策略：fast（快速跃迁，默认）或 exact（步长 120 精确不漏点）")
	valueArg := fs.String("value", "", "按目标数值匹配（多类型与字节序滑动解码）")
	tolArg := fs.Float64("tol", 0, "数值匹配容差（±tol）")
	tryScales := fs.Bool("try-scales", false, "数值匹配时尝试常见倍率（0.1/0.01/0.001/1/10/100）")
	typesArg := fs.String("types", "", "限定数值类型（逗号分隔：uint16,int16,uint32,int32,float32,int64,uint64,float64）")
	ordersArg := fs.String("orders", "", "限定字节序（逗号分隔：AB,BA,ABCD,CDAB,BADC,DCBA）")
	hexArg := fs.String("hex", "", "按原始十六进制字节匹配（例如 41700000）")
	strArg := fs.String("str", "", "按 ASCII 字符串匹配（同时尝试 AB 与 BA）")
	filterArg := fs.String("filter", "nonzero", "结果筛选：all / usable / nonzero（默认）/ zero / changed / error")
	savePath := fs.String("save", "", "将完整原始搜索快照另存为 JSON 文件")
	resumePath := fs.String("resume", "", "从之前中断的快照 JSON 断点续扫")
	refinePath := fs.String("refine", "", "对已有快照 JSON 执行二次筛选（仅重读候选地址）")
	feedbackWait := fs.Duration("wait", 0, "二次筛选前等待设备反馈（0–60s）")
	deltaArg := fs.String("delta", "changed", "二次筛选条件：any / eq / changed / unchanged / inc / dec / initial / toggle")
	viewPath := fs.String("view", "", "离线读取已有快照 JSON 并按 -filter 过滤或导出 CSV（不连设备）")
	csvPath := fs.String("csv", "", "将当前筛选结果导出为点表草稿或异常段 CSV")
	mdPath := fs.String("md", "", "将当前筛选结果与汇总统计导出为 Markdown 巡检报告")
	maxCands := fs.Int("max-candidates", regsearch.DefaultMaxCandidates, "候选结果上限")
	maxTimeouts := fs.Int("max-timeouts", regsearch.DefaultMaxConsecutiveTimeouts, "单站连续超时熔断阈值")
	chunkRegs := fs.Int("chunk", 0, "单次批量读取寄存器数（默认 120，范围 1–125；遇设备限长会自动降载）")
	reqDelay := fs.Duration("delay", 0, "每次总线请求前的节流间隔（如 20ms，用于脆弱 RS485/DTU 链路）")

	if err := fs.Parse(args); err != nil {
		fail("discover 参数错误：%v", err)
	}
	if fs.NArg() > 0 {
		fail("discover 不接受多余位置参数：%s", strings.Join(fs.Args(), " "))
	}

	filter, err := regsearch.FilterFromPreset(*filterArg)
	if err != nil {
		fail("%v", err)
	}

	// Offline view / filter / CSV export mode.
	if *viewPath != "" {
		snap, err := regsearch.LoadSnapshot(*viewPath)
		if err != nil {
			fail("读取搜索快照：%v", err)
		}
		emitDiscover(snap, filter, "offline", *savePath, *csvPath, *mdPath)
		return
	}

	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSignals()

	explicitTimeout := false
	flag.Visit(func(f *flag.Flag) { explicitTimeout = explicitTimeout || f.Name == "timeout" })
	scanTimeout := *timeout
	if !explicitTimeout {
		scanTimeout = 500 * time.Millisecond
	}

	lastProg := time.Now()
	progress := func(p regsearch.Progress) {
		if *jsonOut {
			return
		}
		if time.Since(lastProg) >= 2*time.Second {
			lastProg = time.Now()
			fmt.Fprintf(os.Stderr, "[%s] Slave %d 偏移 %d · 进度 %d/%d · 可用 %d（非0 %d）· 请求 %d %s\n",
				p.Stage, p.Slave, p.Offset, p.DoneUnits, p.TotalUnits, p.Hits, p.NonZero, p.Requests, p.Note)
		}
	}

	// Refine mode.
	if *refinePath != "" {
		prev, err := regsearch.LoadSnapshot(*refinePath)
		if err != nil {
			fail("读取待二次筛选快照：%v", err)
		}
		rspec := regsearch.RefineSpec{
			Filter:    filter,
			Delta:     regsearch.RefineDelta(strings.ToLower(strings.TrimSpace(*deltaArg))),
			Tolerance: *tolArg,
			Timeout:   scanTimeout,
		}
		if *valueArg != "" {
			v, err := strconv.ParseFloat(strings.TrimSpace(*valueArg), 64)
			if err != nil {
				fail("目标值 %q 不是有效数字", *valueArg)
			}
			rspec.Target = v
		}
		if err := regsearch.ValidateRefineSpec(rspec); err != nil {
			fail("%v", err)
		}
		if *feedbackWait < 0 || *feedbackWait > time.Minute {
			fail("等待时间应为 0–60s")
		}
		if !regsearch.WaitForFeedback(ctx, int(feedbackWait.Milliseconds())) {
			fail("等待设备反馈时取消")
		}
		c := connect(ctx, 0)
		defer c.Close()
		snap, err := regsearch.Refine(ctx, c, prev, rspec, progress)
		if err != nil {
			if errors.Is(err, modbus.ErrConnection) {
				fail("二次筛选中途连接断开：%v", err)
			}
			fail("二次筛选失败：%v", err)
		}
		emitDiscover(snap, filter, "refine", *savePath, *csvPath, *mdPath)
		return
	}

	// Resume mode.
	if *resumePath != "" {
		prev, err := regsearch.LoadSnapshot(*resumePath)
		if err != nil {
			fail("读取断点快照：%v", err)
		}
		if prev.Cursor == nil {
			if len(prev.Spec.Slaves) == 0 {
				fail("该快照在阶段 1 中断且尚未发现可续扫站号，请重新执行 discover")
			}
			emitDiscover(prev, filter, "resume", *savePath, *csvPath, *mdPath)
			return
		}
		if prev.Cursor.Complete {
			emitDiscover(prev, filter, "resume", *savePath, *csvPath, *mdPath)
			return
		}
		spec := prev.Spec
		spec.Resume = prev.Cursor
		spec.Timeout = scanTimeout
		if err := spec.Normalize(); err != nil {
			fail("断点快照配置无效：%v", err)
		}
		c := connect(ctx, 0)
		defer c.Close()
		rest, err := regsearch.Scan(ctx, c, spec, progress)
		merged := regsearch.MergeSnapshots(prev, rest)
		if err != nil {
			if *savePath != "" {
				_ = regsearch.SaveSnapshot(*savePath, merged)
			}
			if errors.Is(err, modbus.ErrConnection) {
				fail("续扫中途连接断开：%v", err)
			}
			fail("续扫失败：%v", err)
		}
		emitDiscover(merged, filter, string(spec.Mode), *savePath, *csvPath, *mdPath)
		return
	}

	// Normal two-stage discover (or direct slave register search).
	areas, err := regsearch.ParseAreas(*areasArg)
	if err != nil {
		fail("%v", err)
	}
	spec := regsearch.SearchSpec{
		Areas:                  areas,
		Mode:                   regsearch.ModeSegmented,
		Strategy:               regsearch.FullStrategy(strings.ToLower(strings.TrimSpace(*strategyArg))),
		Timeout:                scanTimeout,
		ChunkRegs:              *chunkRegs,
		RequestDelay:           *reqDelay,
		MaxConsecutiveTimeouts: *maxTimeouts,
		MaxCandidates:          *maxCands,
	}
	if *fullMode {
		spec.Mode = regsearch.ModeFull
	} else {
		ranges, err := regsearch.ParseRanges(*rangeArg)
		if err != nil {
			fail("%v", err)
		}
		spec.Ranges = ranges
	}

	spec.Query, err = buildDiscoverQuery(*valueArg, *tolArg, *tryScales, *typesArg, *ordersArg, *hexArg, *strArg)
	if err != nil {
		fail("%v", err)
	}

	dspec := regsearch.DiscoverSpec{Search: spec}
	if strings.TrimSpace(*slavesArg) != "" {
		slaves, err := parseSlaveList(*slavesArg)
		if err != nil {
			fail("%v", err)
		}
		dspec.Search.Slaves = slaves
	} else {
		dspec.AutoScanSlaves = true
		dspec.FromSlave = *fromSlave
		dspec.ToSlave = *toSlave
		if explicitTimeout {
			dspec.SlaveTimeout = *timeout
		} else {
			dspec.SlaveTimeout = 200 * time.Millisecond
		}
		if strings.TrimSpace(*probeAddr) != "" {
			p, err := slavescan.ParseProbe(*probeAddr)
			if err != nil {
				fail("试探地址 %s：%v", *probeAddr, err)
			}
			dspec.SlaveProbes = []slavescan.Probe{p}
		}
	}

	if err := dspec.Validate(); err != nil {
		fail("%v", err)
	}

	c := connect(ctx, 0)
	defer c.Close()

	if !*jsonOut && !dspec.AutoScanSlaves {
		fmt.Fprintf(os.Stderr, "开始只读搜索（模式=%s，预计最少 %d 次请求，Ctrl+C 可随时停止）\n",
			dspec.Search.Mode, dspec.Search.EstimateMinRequests())
	}

	snap, err := regsearch.Discover(ctx, c, dspec, progress)
	if err != nil {
		if *savePath != "" {
			_ = regsearch.SaveSnapshot(*savePath, snap)
		}
		if errors.Is(err, modbus.ErrConnection) {
			fail("搜索中途连接断开：%v", err)
		}
		fail("搜索失败：%v", err)
	}
	emitDiscover(snap, filter, string(snap.Spec.Mode), *savePath, *csvPath, *mdPath)
}

func emitDiscover(snap regsearch.Snapshot, filter regsearch.FilterSpec, modeLabel, savePath, csvPath, mdPath string) {
	if savePath != "" {
		if err := regsearch.SaveSnapshot(savePath, snap); err != nil {
			fail("保存搜索快照：%v", err)
		}
	}
	view := regsearch.FilterSnapshot(snap, filter)
	if csvPath != "" {
		data, err := regsearch.ExportDraftCSV(view)
		if err != nil {
			fail("生成点表草稿 CSV：%v", err)
		}
		saveNew(csvPath, data)
	}
	if mdPath != "" {
		saveNew(mdPath, regsearch.ExportMarkdownReport(snap, view))
	}
	out := discoverOutput{
		OK:         true,
		Mode:       modeLabel,
		Filter:     filter.Preset,
		SlaveHits:  snap.SlaveHits,
		Summary:    snap.Summary,
		Cursor:     snap.Cursor,
		Spans:      view.Spans,
		Entries:    view.Entries,
		Candidates: view.Candidates,
		Saved:      savePath,
		CSV:        csvPath,
		MD:         mdPath,
	}
	output(out, func() {
		if len(snap.SlaveHits) > 0 {
			fmt.Printf("阶段 1 命中站号（%d 个）：", len(snap.SlaveHits))
			for i, h := range snap.SlaveHits {
				if i > 0 {
					fmt.Print(", ")
				}
				fmt.Printf("%d(%.1fms)", h.Slave, h.RTTMS)
			}
			fmt.Println()
		}
		shownCount := len(view.Candidates)
		if filter.ErrorsOnly {
			shownCount = len(view.Spans)
		} else if shownCount == 0 {
			shownCount = len(view.Entries)
		}
		fmt.Printf("汇总：扫描站号 %d · 请求 %d · 可用 %d（非0 %d / 全0 %d）· 异常段 %d · 当前筛选[%s] 展示 %d 项",
			snap.Summary.SlavesScanned, snap.Summary.Requests, snap.Summary.ReadableEntries,
			snap.Summary.NonZeroEntries, snap.Summary.ZeroEntries, snap.Summary.ErrorSpans,
			filter.Preset, shownCount)
		if snap.Summary.Truncated && snap.Spec.Query.Kind != regsearch.QueryAny {
			fmt.Print("（候选已截断）")
		}
		if snap.Summary.Canceled {
			fmt.Print("（已中断，可断点续扫）")
		}
		fmt.Println()
		if filter.ErrorsOnly {
			for _, sp := range view.Spans {
				fmt.Printf("  Slave %-3d %-2s %-15s 状态=%s 异常=0x%02X (%d)\n",
					sp.Slave, sp.AreaName, sp.RefSpan, sp.State, sp.ExcCode, sp.Count)
			}
		} else if len(view.Candidates) > 0 {
			for _, c := range view.Candidates {
				extra := ""
				if c.ToggleMask != 0 {
					extra = " [" + regsearch.BitLabel(c.ToggleMask) + "]"
				} else if c.Changed {
					extra = fmt.Sprintf(" [变化 <- %s]", c.PrevValueText)
				} else if c.BatchOnly && c.Zero {
					extra = " [批量可读全0]"
				}
				fmt.Printf("  Slave %-3d %-2s %-7s %-7s %-8s = %-16s (Hex %s)%s\n",
					c.Slave, c.AreaName, c.Ref, c.Type, c.Order, c.ValueText, c.Hex, extra)
			}
		} else {
			for _, e := range view.Entries {
				extra := ""
				if e.ToggleMask != 0 {
					extra = " [" + regsearch.BitLabel(e.ToggleMask) + "]"
				} else if e.Changed {
					extra = " [变化]"
				} else if e.BatchOnly && e.Zero {
					extra = " [批量可读全0]"
				}
				fmt.Printf("  Slave %-3d %-2s %-7s = %-6d (Hex %04X)%s\n",
					e.Slave, e.AreaName, e.Ref, e.Raw, e.Raw, extra)
			}
		}
		if csvPath != "" {
			fmt.Printf("已导出结果 CSV：%s\n", csvPath)
		}
		if mdPath != "" {
			fmt.Printf("已导出报告 MD：%s\n", mdPath)
		}
	})
}

func buildDiscoverQuery(valStr string, tol float64, tryScales bool, typesStr, ordersStr, hexStr, strNeedle string) (regsearch.Query, error) {
	q := regsearch.Query{Kind: regsearch.QueryAny, Tolerance: tol, TryCommonScales: tryScales}
	selected := 0
	if strings.TrimSpace(valStr) != "" {
		v, err := strconv.ParseFloat(strings.TrimSpace(valStr), 64)
		if err != nil {
			return q, fmt.Errorf("目标值 %q 不是有效数字", valStr)
		}
		q.Kind = regsearch.QueryNumber
		q.Target = v
		selected++
	}
	if strings.TrimSpace(hexStr) != "" {
		q.Kind = regsearch.QueryHex
		q.Hex = hexStr
		selected++
	}
	if strings.TrimSpace(strNeedle) != "" {
		q.Kind = regsearch.QueryString
		q.Needle = strNeedle
		selected++
	}
	if selected > 1 {
		return q, fmt.Errorf("-value、-hex、-str 一次只能选一种")
	}
	if strings.TrimSpace(typesStr) != "" {
		for _, raw := range strings.Split(typesStr, ",") {
			s := strings.ToUpper(strings.TrimSpace(raw))
			if s == "" {
				continue
			}
			dt := modbus.DataType(s)
			switch dt {
			case modbus.TypeBool, modbus.TypeInt16, modbus.TypeUint16, modbus.TypeInt32, modbus.TypeUint32, modbus.TypeFloat32, modbus.TypeInt64, modbus.TypeUint64, modbus.TypeFloat64:
				q.Types = append(q.Types, dt)
			default:
				return q, fmt.Errorf("不支持的数据类型 %q", raw)
			}
		}
	}
	if strings.TrimSpace(ordersStr) != "" {
		for _, raw := range strings.Split(ordersStr, ",") {
			s := strings.ToUpper(strings.TrimSpace(raw))
			if s == "" {
				continue
			}
			q.Orders = append(q.Orders, modbus.ByteOrder(s))
		}
	}
	return q, q.Normalize()
}

func parseSlaveList(spec string) ([]byte, error) {
	var out []byte
	for _, raw := range strings.Split(spec, ",") {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 255 {
			return nil, fmt.Errorf("站号 %q 无效（应为 1–255）", raw)
		}
		out = append(out, byte(n))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("站号列表为空")
	}
	return out, nil
}
