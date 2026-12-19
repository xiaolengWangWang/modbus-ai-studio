package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modbus-ai-studio/internal/diag"
	ecosystem "modbus-ai-studio/internal/export"
)

var (
	snapshotPath = flag.String("snapshot", "", "将本次 get 的读数及请求统计另存为离线 JSON 快照")
	warnZero     = flag.Bool("warn-zero", false, "点检时标记零值")
	exportDevice = flag.String("device", "modbus_device", "导出配置的设备名称")
	exportPoll   = flag.String("interval", "10s", "导出的采集周期，如 10s")
	exportPath   = flag.String("out", "", "导出配置到新文件，默认标准输出")
)

type readSnapshot struct {
	Version int
	Source  string
	At      time.Time
	Samples []diag.ChecklistSample
	Health  diag.LinkHealthReport
}

// Reports can contain sensitive process data. Never truncate an existing file.
func saveNew(path string, data []byte) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		fail("无法新建 %s：%v", path, err)
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		fail("保存 %s：%v", path, err)
	}
}

func saveReadSnapshot(samples []diag.ChecklistSample, health diag.LinkHealthReport) {
	source := fmt.Sprintf("%s|%q|%q|%d|%d|%s|%d|%d", modeName(mode()), *target, *port, *baud, *dataBit, *parity, *stop, *slave)
	s := readSnapshot{Version: 1, Source: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), At: time.Now().UTC(), Samples: samples, Health: health}
	data, err := json.Marshal(s)
	if err != nil {
		fail("生成快照：%v", err)
	}
	saveNew(*snapshotPath, data)
}

func loadReadSnapshot(path string) readSnapshot {
	data, err := os.ReadFile(path)
	if err != nil {
		fail("读取快照：%v", err)
	}
	var s readSnapshot
	if json.Unmarshal(data, &s) != nil || s.Version != 1 || s.Source == "" || s.At.IsZero() || len(s.Samples) == 0 {
		fail("快照无效，请使用 get 命令的 -snapshot 文件")
	}
	return s
}

func runHealth(path string) {
	s := loadReadSnapshot(path)
	output(map[string]any{"ok": true, "at": s.At, "health": s.Health}, func() {
		fmt.Println("get 快照", s.At.Format(time.RFC3339))
		fmt.Println(s.Health.Format(nil))
	})
}

func runChecklist(args []string) {
	s := loadReadSnapshot(args[0])
	var previous []diag.ChecklistSample
	if len(args) == 2 {
		old := loadReadSnapshot(args[1])
		if old.Source != s.Source || !old.At.Before(s.At) {
			fail("对比需要同一设备和站号的更早快照")
		}
		previous = old.Samples
	}
	diag.MarkUnchanged(s.Samples, previous)
	result := diag.EvaluateChecklist(s.At, "get 离线快照（按采集结束时间点检）", s.Samples,
		diag.ChecklistOptions{WarnZero: *warnZero, WarnUnchanged: len(previous) > 0})
	if *reportFile != "" {
		var data []byte
		switch strings.ToLower(filepath.Ext(*reportFile)) {
		case ".html":
			data = []byte(result.HTML())
		case ".csv":
			data = result.CSV()
		case ".md":
			data = []byte(result.Markdown())
		default:
			fail("点检报告请使用 .md、.html 或 .csv")
		}
		saveNew(*reportFile, data)
	}
	output(map[string]any{"ok": result.Failed == 0, "report": result}, func() { fmt.Print(result.Markdown()) })
	if result.Failed > 0 {
		exitCLI(1)
	}
}

func runExport(name string) {
	imp, _ := loadPoints()
	platform := ecosystem.TargetPlatform(strings.ToLower(name))
	profile := ecosystem.ExportProfile{}
	if platform != ecosystem.ViSCADA {
		if *slave < 1 || *slave > 247 {
			fail("站号应为 1–247")
		}
		if (*target == "") == (*port == "") {
			fail("请指定 -target 或 -port 其中一项")
		}
		profile = ecosystem.ExportProfile{
			DeviceName: strings.TrimSpace(*exportDevice), Mode: modeName(mode()), Address: *target,
			SlaveID: byte(*slave), PollInterval: *exportPoll, BaudRate: *baud,
			FrameFormat: fmt.Sprintf("%d%s%d", *dataBit, strings.ToUpper(*parity), *stop),
		}
		if *port != "" {
			profile.Address = *port
		}
		if profile.Mode == "tcp" && *port != "" || profile.Mode == "rtu" && *target != "" {
			fail("TCP 需要 -target，RTU 需要 -port")
		}
	}
	res := ecosystem.GenerateExplicit(imp.Points, platform, profile)
	for _, note := range append(imp.Notes, imp.Skipped...) {
		res.Issues = append(res.Issues, ecosystem.Diagnostic{Severity: "WARN", Message: note})
	}
	ok := !res.Blocked()
	if ok && *exportPath != "" {
		saveNew(*exportPath, res.Data)
	}
	body := map[string]any{"ok": ok, "blocks": res.Blocks, "issues": res.Issues, "path": *exportPath}
	if !ok {
		body["error"] = "导出预检失败"
	} else if *exportPath == "" {
		body["content"] = string(res.Data)
	}
	output(body, func() {
		for _, d := range res.Issues {
			fmt.Fprintln(os.Stderr, d.Severity, d.Message)
		}
		if ok && *exportPath == "" {
			if _, err := os.Stdout.Write(res.Data); err != nil {
				fail("输出配置：%v", err)
			}
		}
	})
	if !ok {
		exitCLI(1)
	}
}
