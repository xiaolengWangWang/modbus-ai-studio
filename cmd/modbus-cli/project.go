package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/workbench"
)

var (
	projectName = flag.String("project-name", "", "项目名称。diff 基准.json 对比.json 或 project [项目.json]，配合 -out 保存")
	scanFile = flag.String("scan-file", "", "导入已完成的 scan JSON，配合 -gateway 指定网关名")
	gateway = flag.String("gateway", "", "项目中网关的本地名称")
	stationID = flag.Int("profile-id", 0, "编辑指定网关下的设备档案，站号 1–255")
	aliasName = flag.String("profile-name", "", "设备档案名称")
	modelName = flag.String("profile-model", "", "设备型号")
	profileNote = flag.String("profile-note", "", "设备备注")
	allRows = flag.Bool("include-equal", false, "离线比较时包含未变化的点位")
)

func readOfflineFile(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		fail("打开文件：%v", err)
	}
	defer f.Close()
	data, err := workbench.Read(f, limit)
	if err != nil {
		fail("读取文件：%v", err)
	}
	return data
}

func runProject(cmd string, args []string) {
	p := workbench.Project{Name: "现场项目"}
	var err error
	if cmd == "diff" {
		p.Left = readOfflineFile(args[0], workbench.MaxSnapshot)
		p.Right = readOfflineFile(args[1], workbench.MaxSnapshot)
	} else if len(args) == 1 {
		p, err = workbench.Open(readOfflineFile(args[0], workbench.MaxProject))
		if err != nil {
			fail("打开项目：%v", err)
		}
	}
	if *projectName != "" {
		p.Name = strings.TrimSpace(*projectName)
	}
	if *scanFile != "" {
		if err := p.ImportScan(*gateway, readOfflineFile(*scanFile, workbench.MaxSnapshot)); err != nil {
			fail("导入搜索结果：%v", err)
		}
	}
	if *stationID != 0 {
		d := workbench.Device{Gateway: *gateway, Slave: *stationID, Alias: *aliasName, Model: *modelName, Note: *profileNote}
		if err := p.Upsert(d, false); err != nil {
			fail("编辑档案：%v", err)
		}
	}
	p.Sort()
	var rows []diag.SnapshotDiffRow
	paired := p.Left != "" && p.Right != ""
	if paired {
		rows, err = p.Compare(*allRows)
		if err != nil {
			fail("对比失败：%v", err)
		}
	}
	if *reportFile != "" && (!paired || !strings.HasSuffix(strings.ToLower(*reportFile), ".csv") || *reportFile == *exportPath) {
		fail("差分报告需要两份快照，请使用独立的 .csv 文件")
	}
	if *exportPath != "" {
		data, err := p.Encode()
		if err != nil {
			fail("保存项目：%v", err)
		}
		saveNew(*exportPath, data)
	}
	if *reportFile != "" {
		csv, err := diag.FormatSnapshotDiffCSV(rows, false)
		if err != nil {
			fail("差分报告：%v", err)
		}
		saveNew(*reportFile, csv)
	}
	output(map[string]any{"ok": true, "name": p.Name, "devices": p.Devices, "paired": paired, "rows": rows}, func() {
		fmt.Printf("%s · %d 台设备 · 差分 %d 行\n", p.Name, len(p.Devices), len(rows))
		for _, d := range p.Devices {
			fmt.Printf("%s → %d  %s %s %s  %s\n", d.Gateway, d.Slave, d.Alias, d.Model, d.Note, d.Evidence)
		}
		for _, r := range rows {
			a, b := "—", "—"
			if r.Left != nil {
				a = r.Left.ScaledText
			}
			if r.Right != nil {
				b = r.Right.ScaledText
			}
			fmt.Printf("%d %s/%d %s  %s → %s  %s  %s\n", r.Key.SlaveID, r.Key.Area, r.Key.Offset, r.Key.Name, a, b, r.Status, r.DeltaText)
		}
	})
}
