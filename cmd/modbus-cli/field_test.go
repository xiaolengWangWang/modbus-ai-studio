package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetSnapshotAndOfflineChecks(t *testing.T) {
	addr, file := heatStation(t)
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one.json"), filepath.Join(dir, "two.json")
	for _, path := range []string{one, two} {
		v, code := jsonCLI(t, "-target", addr, "-points", file, "-snapshot", path, "get", "运行模式")
		if code != 0 || v["ok"] != true {
			t.Fatal(v, code)
		}
	}
	project := filepath.Join(dir, "project.json")
	csv := filepath.Join(dir, "diff.csv")
	v, code := jsonCLI(t, "-out", project, "-report", csv, "diff", one, two)
	if code != 0 || v["paired"] != true {
		t.Fatal(v, code)
	}
	v, code = jsonCLI(t, "-include-equal", "project", project)
	if code != 0 || len(v["rows"].([]any)) != 1 {
		t.Fatal(v, code)
	}
	if _, code = jsonCLI(t, "-out", project, "project", project); code == 0 {
		t.Fatal("overwrote existing project")
	}
	v, code = jsonCLI(t, "health", one)
	if code != 0 || v["health"].(map[string]any)["Grade"] != "样本不足" {
		t.Fatal(v, code)
	}
	v, code = jsonCLI(t, "health", two, one)
	if code != 0 || v["snapshots"] != float64(2) ||
		v["health"].(map[string]any)["Profiles"].([]any)[0].(map[string]any)["Attempts"] != float64(2) {
		t.Fatal(v, code)
	}
	if _, code = jsonCLI(t, "health", one, one); code == 0 {
		t.Fatal("duplicated snapshot counted")
	}
	for _, ext := range []string{".html", ".md", ".csv"} {
		out := filepath.Join(dir, "check"+ext)
		v, code = jsonCLI(t, "-report", out, "checklist", two, one)
		data, err := os.ReadFile(out)
		if code != 0 || err != nil || !strings.Contains(string(data), "死值") ||
			!strings.Contains(string(data), v["report"].(map[string]any)["PayloadSHA256"].(string)) {
			t.Fatal(v, code, err, string(data))
		}
	}
	if _, code = jsonCLI(t, "checklist", one, one); code == 0 {
		t.Fatal("same sample accepted for comparison")
	}
	if _, code = jsonCLI(t, "-report", one, "checklist", two); code == 0 {
		t.Fatal("invalid report format")
	}
}

func TestOfflineConfigurationExport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "points.csv")
	if err := os.WriteFile(path, []byte("地址,名称,类型\n40001#0,开关,BOOL\n40001#1,运行,BOOL\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(dir, "fields.csv")
	v, code := jsonCLI(t, "-points", path, "-mapping", mapping, "-port", "file://COM3", "export", "telegraf")
	data, err := os.ReadFile(mapping)
	if err != nil || strings.Count(string(data), "reg_4x_0") != 2 {
		t.Fatal(string(data), err)
	}
	if code != 0 || !strings.Contains(v["content"].(string), "reg_4x_0") || strings.Count(v["content"].(string), "file://") != 1 {
		t.Fatal(v, code)
	}
	v, code = jsonCLI(t, "-points", path, "-mode", "rtu-over-tcp", "-target", "localhost:502", "export", "nodered")
	if code == 0 || v["content"] != nil || v["ok"] != false {
		t.Fatal(v, code)
	}
	v, code = jsonCLI(t, "-points", path, "-target", "localhost:502", "export", "nodered")
	if code != 0 || !json.Valid([]byte(v["content"].(string))) {
		t.Fatal(v, code)
	}
	v, code = jsonCLI(t, "-points", path, "-out", path, "export", "viscada")
	if code == 0 {
		t.Fatal("overwrote source", v)
	}
	text, code := cli(t, "-points", path, "export", "viscada")
	if code != 0 || !strings.HasPrefix(text, "\uFEFF") || !strings.Contains(text, "开关") {
		t.Fatal(code, text)
	}
}
