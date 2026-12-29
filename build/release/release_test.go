package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func testRelease(t *testing.T, version string) *release {
	dist := t.TempDir()
	return &release{dist: dist, version: version, tag: "v" + version, log: log.New(io.Discard, "", 0)}
}

func TestVersionOf(t *testing.T) {
	src := []byte("package main\n\n// version 在打包时覆盖。\nvar version = \"1.2.3\"\r\n\nfunc main() {}\n")
	if v := versionOf(src); v != "1.2.3" {
		t.Fatalf("versionOf = %q", v)
	}
	if v := versionOf([]byte(`var version = "dev"`)); v != "" {
		t.Fatalf("非 x.y.z 版本号应为空，得到 %q", v)
	}
}

func testAssets(version string) []asset {
	var assets []asset
	for i, name := range packages(version) {
		assets = append(assets, asset{name, int64(i + 1), strings.Repeat(string(rune('a'+i)), 64)})
	}
	return assets
}

func validParityDoc(version, pkg string) string {
	return "# 与 Windows 桌面版的功能差异\n\n目标版本：" + version + "\nWindows 基准版本：" + version + "\n对应安装包：" + pkg + "\n检查日期：2026-10-15\n\n| 功能 | Windows 标准版 | Windows 兼容版 | 本版状态 | 原因 | 处理决定 | 验证依据 |\n| --- | --- | --- | --- | --- | --- | --- |\n| 软件渲染 | 不支持 | 支持 | 不适用 | 平台不同 | 不适用 | platform/windows.go |\n"
}

func TestParityNames(t *testing.T) {
	version := "2.0.0"
	want := []string{
		"ModbusAIStudio-2.0.0-macOS-Intel.dmg-differences.md",
		"ModbusAIStudio-2.0.0-macOS-AppleSilicon.dmg-differences.md",
		"ModbusAIStudio-Web-2.0.0-Linux-x64.tar.gz-differences.md",
		"ModbusAIStudio-Web-2.0.0-Linux-arm64.tar.gz-differences.md",
		"ModbusAIStudio-Web-2.0.0-Linux-loong64.tar.gz-differences.md",
	}
	if got := parityDocs(version); !slices.Equal(got, want) {
		t.Fatalf("parityDocs = %v, want %v", got, want)
	}
	if got := releaseAssets(version); !slices.Equal(got, append(packages(version), want...)) {
		t.Fatalf("releaseAssets = %v", got)
	}
}

func TestParityDocValidation(t *testing.T) {
	pkg := "ModbusAIStudio-2.0.0-macOS-Intel.dmg"
	path := filepath.Join(t.TempDir(), "parity.md")
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid", validParityDoc("2.0.0", pkg), true},
		{"wrong version", validParityDoc("2.0.1", pkg), false},
		{"wrong package", validParityDoc("2.0.0", "other.dmg"), false},
		{"missing decision", strings.Replace(validParityDoc("2.0.0", pkg), "处理决定", "计划", 1), false},
		{"placeholder", validParityDoc("2.0.0", pkg) + "\n{{TODO}}", false},
		{"encrypted", "E-SafeNet encrypted content", false},
		{"NUL", validParityDoc("2.0.0", pkg) + "\x00", false},
		{"invalid UTF-8", validParityDoc("2.0.0", pkg) + "\xff", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := checkParityDoc(path, "2.0.0", pkg); (err == nil) != tc.valid {
				t.Fatalf("checkParityDoc error = %v, valid = %v", err, tc.valid)
			}
		})
	}
}

func TestParityExtractionRejectsMissingOrDuplicate(t *testing.T) {
	ci, dst := t.TempDir(), t.TempDir()
	name := parityDocs("2.0.0")[0]
	writeZip(t, filepath.Join(ci, "one.zip"), map[string]string{name: "one"})
	if err := extractInstallers(ci, dst, parityDocs("2.0.0")); err == nil {
		t.Fatal("missing parity documents should fail")
	}
	writeZip(t, filepath.Join(ci, "two.zip"), map[string]string{name: "duplicate"})
	if err := extractInstallers(ci, dst, []string{name}); err == nil {
		t.Fatal("duplicate parity document should fail")
	}
}

func TestParitySourceDocuments(t *testing.T) {
	for _, name := range parityDocs("2.0.0") {
		template := "macos.md"
		if strings.Contains(name, "-Linux-") {
			template = "linux-web.md"
		}
		b, err := readText(filepath.Join("..", "..", "docs", "platform-parity", template))
		if err != nil {
			t.Fatal(err)
		}
		pkg := strings.TrimSuffix(name, "-differences.md")
		body := strings.ReplaceAll(strings.ReplaceAll(string(b), "{{VERSION}}", "2.0.0"), "{{PACKAGE}}", pkg)
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := checkParityDoc(path, "2.0.0", pkg); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// 生成的说明要能被程序的检查更新代码认出三个平台的安装包和校验值（Linux Web 版的包不干扰），更新内容不含 SHA-256 段落。
func TestNotesReadableByUpdater(t *testing.T) {
	assets := testAssets("1.2.3")
	summary := "# Modbus AI Studio 1.2.3\n\n- 修复"
	rel := localView(withChecksums(summary, assets), assets)
	if err := checkUpdaterView(rel, assets, false, false); err != nil {
		t.Fatal(err)
	}
	if rel.Notes() != summary {
		t.Fatalf("更新内容 = %q", rel.Notes())
	}
	if err := checkUpdaterView(rel, assets, true, false); err == nil {
		t.Fatal("没有备用下载源时应报错")
	}
	assets[0].SHA256 = strings.Repeat("f", 64)
	if err := checkUpdaterView(rel, assets, false, false); err == nil {
		t.Fatal("校验值对不上时应报错")
	}
}

func TestWindowsOnlyNotesReadableByUpdater(t *testing.T) {
	version := "2.1.0"
	names := installers(version)
	if got, want := releaseAssetsFor(version, true), []string{names[0], names[3]}; !slices.Equal(got, want) {
		t.Fatalf("Windows-only assets = %v, want %v", got, want)
	}
	assets := []asset{
		{names[0], 10, strings.Repeat("a", 64)},
		{names[3], 20, strings.Repeat("b", 64)},
	}
	rel := localView(withChecksums("# Modbus AI Studio 2.1.0\n\n- Windows 报文刷新优化", assets), assets)
	if err := checkUpdaterView(rel, assets, false, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := rel.Asset("darwin", "amd64"); ok {
		t.Fatal("Windows-only 发布不应包含 macOS 安装包")
	}
}

func TestWindowsOnlyArtifactNames(t *testing.T) {
	r := testRelease(t, "2.1.0")
	r.windowsOnly = true
	if got, want := r.artifactNames(), []string{"installers-Linux"}; !slices.Equal(got, want) {
		t.Fatalf("Windows-only CI artifacts = %v, want %v", got, want)
	}
}

func TestSummary(t *testing.T) {
	r := testRelease(t, "1.2.3")
	write := func(s string) {
		if err := os.WriteFile(r.file("-summary.md"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("\xef\xbb\xbf# Modbus AI Studio 1.2.3\r\n\r\n- 修复\r\n")
	if s, err := r.summary(); err != nil || s != "# Modbus AI Studio 1.2.3\n\n- 修复" {
		t.Fatalf("summary = %q, %v", s, err)
	}
	for _, bad := range []string{"# Modbus AI Studio 1.2.2\n\n- 上一版", "# Modbus AI Studio 1.2.3\n\n## SHA-256\n"} {
		write(bad)
		if _, err := r.summary(); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}
}

func preparedRelease(t *testing.T) (*release, manifest, string) {
	t.Helper()
	r := testRelease(t, "1.2.3")
	r.root = r.dist
	r.dist = filepath.Join(r.root, "dist")
	if err := os.Mkdir(r.dist, 0o755); err != nil {
		t.Fatal(err)
	}
	m := manifest{Version: "1.2.3", Commit: strings.Repeat("a", 40)}
	for _, name := range releaseAssets("1.2.3") {
		body := []byte("installer " + name)
		if strings.HasSuffix(name, "-differences.md") {
			body = []byte(validParityDoc("1.2.3", strings.TrimSuffix(name, "-differences.md")))
		}
		if err := os.WriteFile(filepath.Join(r.dist, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		m.Assets = append(m.Assets, asset{name, int64(len(body)), sha256Hex(body)})
	}
	return r, m, withChecksums("# Modbus AI Studio 1.2.3\n\n- 初稿", m.Assets)
}

func TestLoadRejectsChangedParityDocument(t *testing.T) {
	r, m, notes := preparedRelease(t)
	writePreparedRecord(t, r, m, notes)
	name := parityDocs("1.2.3")[0]
	if err := os.WriteFile(filepath.Join(r.dist, name), []byte(validParityDoc("1.2.3", strings.TrimSuffix(name, "-differences.md"))+"\nchanged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.load(); err == nil {
		t.Fatal("changed parity document should fail checksum validation")
	}
}

func writePreparedRecord(t *testing.T, r *release, m manifest, notes string) {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.file("-assets.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.file(".md"), []byte(notes), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAllowsEditedReleaseBody(t *testing.T) {
	r, m, notes := preparedRelease(t)
	notes = strings.Replace(notes, "- 初稿", "- 补充本次修复的说明\n\n可以调整发布正文。", 1)
	// 记录里的安装包顺序无需与发布说明相同，但三个平台都必须在。
	m.Assets[0], m.Assets[2] = m.Assets[2], m.Assets[0]
	writePreparedRecord(t, r, m, notes)
	got, body, err := r.load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != m.Version || got.Commit != m.Commit || !slices.Equal(got.Assets, m.Assets) || body != notes {
		t.Fatalf("load 没有保留核对记录与编辑后的正文：%+v %q", got, body)
	}
}

func TestLoadRejectsInvalidManifest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*manifest)
	}{
		{"different version", func(m *manifest) { m.Version = "1.2.4" }},
		{"nonhex commit", func(m *manifest) { m.Commit = strings.Repeat("g", 40) }},
		{"uppercase commit", func(m *manifest) { m.Commit = strings.Repeat("A", 40) }},
		{"short commit", func(m *manifest) { m.Commit = strings.Repeat("a", 39) }},
		{"missing installer", func(m *manifest) { m.Assets = m.Assets[:2] }},
		{"extra installer", func(m *manifest) { m.Assets = append(m.Assets, m.Assets[0]) }},
		{"duplicate installer", func(m *manifest) { m.Assets[1] = m.Assets[0] }},
		{"nonhex checksum", func(m *manifest) { m.Assets[0].SHA256 = strings.Repeat("g", 64) }},
		{"uppercase checksum", func(m *manifest) { m.Assets[0].SHA256 = strings.ToUpper(m.Assets[0].SHA256) }},
		{"short checksum", func(m *manifest) { m.Assets[0].SHA256 = m.Assets[0].SHA256[:63] }},
		{"zero size", func(m *manifest) { m.Assets[0].Size = 0 }},
		{"negative size", func(m *manifest) { m.Assets[0].Size = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, m, notes := preparedRelease(t)
			tc.mutate(&m)
			writePreparedRecord(t, r, m, notes)
			if _, _, err := r.load(); err == nil {
				t.Fatal("无效的安装包记录应在发布前报错")
			}
		})
	}
}

func TestLoadRejectsInvalidReleaseVersion(t *testing.T) {
	for _, version := range []string{"dev", "1.2", "v1.2.3", "1.2.3-beta"} {
		t.Run(version, func(t *testing.T) {
			r, m, notes := preparedRelease(t)
			r.version, m.Version = version, version
			writePreparedRecord(t, r, m, notes)
			if _, _, err := r.load(); err == nil {
				t.Fatal("不是 x.y.z 的版本号应报错")
			}
		})
	}
}

func TestLoadRejectsUnexpectedInstallerPaths(t *testing.T) {
	for _, name := range []string{
		"unrelated.zip",
		"ModbusAIStudio-1.2.4-Windows-x64.zip",
		"../outside.zip",
		`..\outside.zip`,
		"absolute",
	} {
		t.Run(name, func(t *testing.T) {
			r, m, _ := preparedRelease(t)
			pkg := filepath.Join(r.dist, name)
			if name == "absolute" {
				name = filepath.Join(r.root, "outside.zip")
				pkg = name
			}
			body := []byte("unexpected installer")
			if err := os.WriteFile(pkg, body, 0o644); err != nil {
				t.Fatal(err)
			}
			m.Assets[0] = asset{name, int64(len(body)), sha256Hex(body)}
			writePreparedRecord(t, r, m, withChecksums("# Modbus AI Studio 1.2.3", m.Assets))
			if _, _, err := r.load(); err == nil {
				t.Fatal("不属于本版本的安装包或越界路径应报错")
			}
		})
	}
}

func TestLoadRejectsEmptyOrChangedInstaller(t *testing.T) {
	for _, body := range []string{"", "changed installer"} {
		t.Run(body, func(t *testing.T) {
			r, m, notes := preparedRelease(t)
			if err := os.WriteFile(filepath.Join(r.dist, m.Assets[0].Name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if body == "" {
				m.Assets[0].Size = 0
				m.Assets[0].SHA256 = sha256Hex(nil)
				notes = withChecksums("# Modbus AI Studio 1.2.3", m.Assets)
			}
			writePreparedRecord(t, r, m, notes)
			if _, _, err := r.load(); err == nil {
				t.Fatal("空安装包或已修改的安装包应报错")
			}
		})
	}
}

func TestLoadRejectsBrokenReleaseNotes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(string, manifest) string
	}{
		{"different title", func(notes string, _ manifest) string {
			return strings.Replace(notes, "# Modbus AI Studio 1.2.3", "# Modbus AI Studio 1.2.4", 1)
		}},
		{"missing title", func(notes string, _ manifest) string {
			return strings.TrimPrefix(notes, "# Modbus AI Studio 1.2.3\n")
		}},
		{"missing checksum", func(notes string, m manifest) string {
			return strings.Replace(notes, m.Assets[0].SHA256+"  "+m.Assets[0].Name+"\n", "", 1)
		}},
		{"changed checksum", func(notes string, m manifest) string {
			return strings.Replace(notes, m.Assets[0].SHA256, strings.Repeat("0", 64), 1)
		}},
		{"changed checksum filename", func(notes string, m manifest) string {
			return strings.Replace(notes, m.Assets[0].Name, "previous-Windows-x64.zip", 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, m, notes := preparedRelease(t)
			writePreparedRecord(t, r, m, tc.mutate(notes, m))
			if _, _, err := r.load(); err == nil {
				t.Fatal("标题或校验段被破坏的发布说明应报错")
			}
		})
	}
}

const goodReadme = "\xef\xbb\xbfModbus AI Studio 1.2.3\r\n\r\n日志超过 50 MB 时分卷；关闭窗口隐藏到托盘，采集继续。\r\n\r\n### 1.2.3 修复\r\n\r\n- 修复。\r\n\r\n### 1.2.2 上一版\r\n"

func TestHasChangelog(t *testing.T) {
	for text, want := range map[string]bool{
		"说明\n\n### 1.2.3 修复检测\n- 修复":  true,
		"说明\r\n### 1.2.3\r\n":         true,
		"### 1.2.3":                   true,
		"### 1.2.30 以后\n":             false,
		"### 1.2.2 上一版\n- 提到 1.2.3\n": false,
		"#### 1.2.3 小标题\n":            false,
	} {
		if got := hasChangelog([]byte(text), "1.2.3"); got != want {
			t.Errorf("hasChangelog(%q) = %v", text, got)
		}
	}
}

func TestCheckReadme(t *testing.T) {
	if err := checkReadme([]byte(goodReadme), "1.2.3"); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"没有 BOM": strings.TrimPrefix(goodReadme, "\xef\xbb\xbf"),
		"LF 换行":  strings.ReplaceAll(goodReadme, "\r\n", "\n"),
		"被加密":    "\xef\xbb\xbfb\x14#e+\x00E-SafeNet\x00LOCK",
		"模板没展开":  goodReadme + "{{VERSION}}\r\n",
		"版本号不对":  strings.ReplaceAll(goodReadme, "1.2.3", "1.2.4"),
		"没有更新记录": strings.ReplaceAll(goodReadme, "### 1.2.3 修复", "说明"),
		"少了托盘说明": strings.ReplaceAll(goodReadme, "托盘", "后台"),
	} {
		if err := checkReadme([]byte(bad), "1.2.3"); err == nil {
			t.Errorf("%s：应报错", name)
		}
	}
}

func writeZip(t *testing.T, path string, files map[string]string, repeat ...string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string) {
		t.Helper()
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, files[name]); err != nil {
			t.Fatal(err)
		}
	}
	for name := range files {
		add(name)
	}
	for _, name := range repeat {
		add(name)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUnpackWindowsRejectsDuplicateFiles(t *testing.T) {
	const top = "ModbusAIStudio-1.2.3-Windows-x64/"
	files := map[string]string{
		top + "ModbusAIStudio.exe": "MZ",
		top + "README.txt":         goodReadme,
		top + "LICENSE":            "MIT",
	}
	for name := range files {
		t.Run(strings.TrimPrefix(name, top), func(t *testing.T) {
			pkg := filepath.Join(t.TempDir(), strings.TrimSuffix(top, "/")+".zip")
			writeZip(t, pkg, files, name)
			if err := unpackWindows(pkg, "1.2.3", t.TempDir()); err == nil || !strings.Contains(err.Error(), "重复的 "+name) {
				t.Fatalf("expected duplicate entry %s to be rejected, got %v", name, err)
			}
		})
	}
}

func TestUnpackWindows(t *testing.T) {
	top := "ModbusAIStudio-1.2.3-Windows-x64/"
	good := map[string]string{top: "", top + "ModbusAIStudio.exe": "MZ", top + "README.txt": goodReadme}
	pkg := filepath.Join(t.TempDir(), "ModbusAIStudio-1.2.3-Windows-x64.zip")
	writeZip(t, pkg, good)
	dir := t.TempDir()
	if err := unpackWindows(pkg, "1.2.3", dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ModbusAIStudio.exe")); string(b) != "MZ" {
		t.Fatalf("exe 没解压出来：%q", b)
	}
	for name, files := range map[string]map[string]string{
		"多了命令行工具": {top + "ModbusAIStudio.exe": "MZ", top + "README.txt": goodReadme, top + "modbus-cli.exe": "MZ"},
		"反斜杠路径":   {top + "ModbusAIStudio.exe": "MZ", "ModbusAIStudio-1.2.3-Windows-x64\\README.txt": goodReadme},
		"缺少说明":    {top + "ModbusAIStudio.exe": "MZ"},
		"说明是 LF":  {top + "ModbusAIStudio.exe": "MZ", top + "README.txt": strings.ReplaceAll(goodReadme, "\r\n", "\n")},
	} {
		writeZip(t, pkg, files)
		if err := unpackWindows(pkg, "1.2.3", t.TempDir()); err == nil {
			t.Errorf("%s：应报错", name)
		}
	}

	// 兼容版另带 Mesa 的两个 DLL 和许可声明，少一个都不行；普通版不能带
	ctop := "ModbusAIStudio-1.2.3-Windows-x64-Compat/"
	compat := map[string]string{ctop + "ModbusAIStudio.exe": "MZ", ctop + "README.txt": goodReadme,
		ctop + "opengl32.dll": "MZ", ctop + "libgallium_wgl.dll": "MZ", ctop + "Mesa-LICENSE.txt": "MIT"}
	cpkg := filepath.Join(t.TempDir(), "ModbusAIStudio-1.2.3-Windows-x64-Compat.zip")
	writeZip(t, cpkg, compat)
	if err := unpackWindows(cpkg, "1.2.3", t.TempDir()); err != nil {
		t.Fatalf("兼容版：%v", err)
	}
	delete(compat, ctop+"libgallium_wgl.dll")
	writeZip(t, cpkg, compat)
	if err := unpackWindows(cpkg, "1.2.3", t.TempDir()); err == nil {
		t.Error("兼容版缺 libgallium_wgl.dll 时应报错")
	}
	writeZip(t, pkg, map[string]string{top + "ModbusAIStudio.exe": "MZ", top + "README.txt": goodReadme, top + "opengl32.dll": "MZ"})
	if err := unpackWindows(pkg, "1.2.3", t.TempDir()); err == nil {
		t.Error("普通版带了 opengl32.dll 应报错：放在 exe 旁边就会一直用软件渲染")
	}
}

// 官方工具链编译的程序（这里用 go 命令本身；测试程序里有检查用的字符串，不能用）在 Win7 上起不来，兼容版的核对要拦下。
func TestCheckWin7RejectsOfficialToolchain(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile(gobin)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ModbusAIStudio.exe"), b, 0o755)
	if err := checkWin7(dir); err == nil || !strings.Contains(err.Error(), "go-legacy-win7") {
		t.Fatalf("应报出不是 go-legacy-win7 编译的：%v", err)
	}
}

func TestExtractInstallers(t *testing.T) {
	ci, dst := t.TempDir(), t.TempDir()
	names := packages("1.2.3")
	linux := map[string]string{names[0]: "win", names[3]: "win compat"}
	for _, name := range webPackages("1.2.3") {
		linux[name] = "web"
	}
	for _, name := range cliPackages("1.2.3") {
		linux[name] = "cli"
	}
	writeZip(t, filepath.Join(ci, "installers-Linux.zip"), linux)
	writeZip(t, filepath.Join(ci, "installers-macOS.zip"), map[string]string{names[1]: "intel", names[2]: "arm", "other.txt": "x"})
	if err := extractInstallers(ci, dst, names); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, names[2])); string(b) != "arm" {
		t.Fatalf("没取出 %s", names[2])
	}
	os.Remove(filepath.Join(ci, "installers-Linux.zip"))
	if err := extractInstallers(ci, dst, names); err == nil {
		t.Fatal("缺少 Windows 安装包时应报错")
	}
}

// elfHeader 是只有文件头的最小 ELF，够 debug/elf 认出架构。
func elfHeader(t *testing.T, m elf.Machine) []byte {
	t.Helper()
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(m), Version: 1, Ehsize: 64}
	copy(h.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	var buf bytes.Buffer
	if err := binary.Write(&buf, binary.LittleEndian, h); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type tarEntry struct {
	name string
	mode int64
	body []byte
}

func writeTarGz(t *testing.T, path string, entries []tarEntry) {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write(e.body)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Linux Web 版的包：只有可执行、架构对得上的 modbus-web 和明文说明。
func TestCheckLinuxWeb(t *testing.T) {
	names := webPackages("1.2.3")
	readme := []byte("Modbus AI Studio Web 版 1.2.3（Linux x64）\n")
	good := func(name string, m elf.Machine) []tarEntry {
		top := strings.TrimSuffix(name, ".tar.gz") + "/"
		return []tarEntry{{top + "modbus-web", 0o755, elfHeader(t, m)}, {top + "README.txt", 0o644, readme}}
	}
	dir := t.TempDir()
	for name, m := range map[string]elf.Machine{names[0]: elf.EM_X86_64, names[1]: elf.EM_AARCH64, names[2]: elf.EM_LOONGARCH} {
		pkg := filepath.Join(dir, name)
		writeTarGz(t, pkg, good(name, m))
		if err := checkLinuxWeb(pkg, "1.2.3"); err != nil {
			t.Fatalf("%s：%v", name, err)
		}
	}
	loong := filepath.Join(dir, names[2])
	writeTarGz(t, loong, good(names[2], elf.EM_AARCH64))
	if err := checkLinuxWeb(loong, "1.2.3"); err == nil {
		t.Fatal("LoongArch 包不得包含 ARM64 程序")
	}
	pkg := filepath.Join(dir, names[1])
	for what, mutate := range map[string]func([]tarEntry) []tarEntry{
		"ARM64 包里是 x64 程序": func(e []tarEntry) []tarEntry { e[0].body = elfHeader(t, elf.EM_X86_64); return e },
		"程序没有可执行位":         func(e []tarEntry) []tarEntry { e[0].mode = 0o644; return e },
		"程序不是 ELF":         func(e []tarEntry) []tarEntry { e[0].body = []byte("MZ"); return e },
		"说明被加密":            func(e []tarEntry) []tarEntry { e[1].body = []byte("b\x14#e+\x00E-SafeNet\x00LOCK"); return e },
		"说明里没有版本号":         func(e []tarEntry) []tarEntry { e[1].body = []byte("Modbus AI Studio Web\n"); return e },
		"缺少说明":             func(e []tarEntry) []tarEntry { return e[:1] },
		"多了文件":             func(e []tarEntry) []tarEntry { return append(e, tarEntry{e[0].name + ".bak", 0o644, []byte("x")}) },
	} {
		writeTarGz(t, pkg, mutate(good(names[1], elf.EM_AARCH64)))
		if err := checkLinuxWeb(pkg, "1.2.3"); err == nil {
			t.Errorf("%s：应报错", what)
		}
	}
}

// machoHeader、peHeader 是只有文件头的最小 Mach-O、PE，够 debug/macho、debug/pe 认出 CPU。
func machoHeader(t *testing.T, cpu macho.Cpu) []byte {
	t.Helper()
	var buf bytes.Buffer
	h := macho.FileHeader{Magic: macho.Magic64, Cpu: cpu, Type: macho.TypeExec}
	if err := binary.Write(&buf, binary.LittleEndian, h); err != nil {
		t.Fatal(err)
	}
	buf.Write(make([]byte, 4)) // 64 位文件头多 4 字节保留
	return buf.Bytes()
}

func peHeader(t *testing.T, machine uint16) []byte {
	t.Helper()
	b := make([]byte, 0x80) // debug/pe 先读 96 字节的 DOS 头
	copy(b, "MZ")
	binary.LittleEndian.PutUint32(b[0x3c:], 0x80)
	var buf bytes.Buffer
	buf.Write(b)
	buf.WriteString("PE\x00\x00")
	if err := binary.Write(&buf, binary.LittleEndian, pe.FileHeader{Machine: machine}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// modbus-cli 的包：顶层目录下只有对应系统和 CPU 的程序和明文说明，说明里有版本号。
func TestCheckCLI(t *testing.T) {
	names := cliPackages("1.2.3")
	readme := []byte("Modbus AI Studio 命令行工具 modbus-cli 1.2.3\n")
	dir := t.TempDir()
	bins := map[string][]byte{
		names[1]: machoHeader(t, macho.CpuAmd64), names[2]: machoHeader(t, macho.CpuArm64),
		names[3]: elfHeader(t, elf.EM_X86_64), names[4]: elfHeader(t, elf.EM_AARCH64),
	}
	good := func(name string, bin []byte) []tarEntry {
		top := strings.TrimSuffix(name, ".tar.gz") + "/"
		return []tarEntry{{top + "modbus-cli", 0o755, bin}, {top + "README.txt", 0o644, readme}}
	}
	for name, bin := range bins {
		pkg := filepath.Join(dir, name)
		writeTarGz(t, pkg, good(name, bin))
		if err := checkCLI(pkg, "1.2.3"); err != nil {
			t.Fatalf("%s：%v", name, err)
		}
	}
	win := filepath.Join(dir, names[0])
	top := strings.TrimSuffix(names[0], ".zip") + "/"
	writeZip(t, win, map[string]string{top + "modbus-cli.exe": string(peHeader(t, pe.IMAGE_FILE_MACHINE_AMD64)), top + "README.txt": "\xef\xbb\xbf" + string(readme)})
	if err := checkCLI(win, "1.2.3"); err != nil {
		t.Fatalf("%s：%v", names[0], err)
	}
	writeZip(t, win, map[string]string{top + "modbus-cli.exe": string(peHeader(t, pe.IMAGE_FILE_MACHINE_ARM64)), top + "README.txt": string(readme)})
	if checkCLI(win, "1.2.3") == nil {
		t.Error("Windows 包里是 ARM64 程序：应报错")
	}
	pkg := filepath.Join(dir, names[2])
	for what, mutate := range map[string]func([]tarEntry) []tarEntry{
		"Apple Silicon 包里是 Intel 程序": func(e []tarEntry) []tarEntry { e[0].body = machoHeader(t, macho.CpuAmd64); return e },
		"macOS 包里是 Linux 程序":         func(e []tarEntry) []tarEntry { e[0].body = elfHeader(t, elf.EM_AARCH64); return e },
		"程序没有可执行位":                   func(e []tarEntry) []tarEntry { e[0].mode = 0o644; return e },
		"说明被加密":                      func(e []tarEntry) []tarEntry { e[1].body = []byte("b\x14#e+\x00E-SafeNet\x00LOCK"); return e },
		"说明被加密（标记不完整）": func(e []tarEntry) []tarEntry {
			e[1].body = []byte("b\x14#e\x12\x00\xee\x01\x00\x00\x00\x01E-Safe\x89s\x95")
			return e
		},
		"说明里没有版本号": func(e []tarEntry) []tarEntry { e[1].body = []byte("modbus-cli\n"); return e },
		"缺少说明":     func(e []tarEntry) []tarEntry { return e[:1] },
		"多了文件":     func(e []tarEntry) []tarEntry { return append(e, tarEntry{e[0].name + ".bak", 0o644, []byte("x")}) },
	} {
		writeTarGz(t, pkg, mutate(good(names[2], machoHeader(t, macho.CpuArm64))))
		if err := checkCLI(pkg, "1.2.3"); err == nil {
			t.Errorf("%s：应报错", what)
		}
	}
}

func TestCheckDMG(t *testing.T) {
	dmg := filepath.Join(t.TempDir(), "a.dmg")
	b := make([]byte, 2<<20)
	os.WriteFile(dmg, b, 0o644)
	if checkDMG(dmg) == nil {
		t.Fatal("没有 koly 块时应报错")
	}
	copy(b[len(b)-512:], "koly")
	os.WriteFile(dmg, b, 0o644)
	if err := checkDMG(dmg); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dmg, b[len(b)-1024:], 0o644)
	if checkDMG(dmg) == nil {
		t.Fatal("文件太小时应报错")
	}
}

func TestCheckWinres(t *testing.T) {
	res := `{
  "RT_GROUP_ICON": {"GLFW_ICON": {"0000": "GLFW_ICON_0000.ico"}},
  "RT_MANIFEST": {"#1": {"0409": {"dpi-awareness": "per monitor v2"}}},
  "RT_VERSION": {"#1": {"0409": {"fixed": {"file_version": "1.2.3.0", "product_version": "1.2.3.0"}}}}
}`
	if err := checkWinres([]byte(res), "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if checkWinres([]byte(res), "1.2.4") == nil {
		t.Fatal("版本号不对时应报错")
	}
	for _, bad := range []string{
		strings.Replace(res, "GLFW_ICON", "APP_ICON", 1),
		strings.Replace(res, "per monitor v2", "system", 1),
	} {
		if checkWinres([]byte(bad), "1.2.3") == nil {
			t.Errorf("应报错：%s", bad)
		}
	}
}

// 下载断开后从 .part 接着下；内容不对时删掉 .part 报错。
func TestDownloadResumes(t *testing.T) {
	body := bytes.Repeat([]byte("modbus"), 1000)
	var mu sync.Mutex
	var ranges []string
	requests := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(ranges)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		ranges = append(ranges, req.Header.Get("Range"))
		mu.Unlock()
		http.ServeContent(w, req, "a.zip", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "a.zip")
	os.WriteFile(path+".part", body[:1000], 0o644)
	sum := sha256Hex(body)
	if err := download(context.Background(), srv.URL, "", path, int64(len(body)), sum); err != nil {
		t.Fatal(err)
	}
	if got := requests(); !fileMatches(path, int64(len(body)), sum) || !slices.Equal(got, []string{"bytes=1000-"}) {
		t.Fatalf("没有从断开处接着下：%q", got)
	}
	if err := download(context.Background(), srv.URL, "", path, int64(len(body)), sum); err != nil || len(requests()) != 1 {
		t.Fatalf("已下好的文件不该再下：%v %q", err, requests())
	}
	bad := filepath.Join(t.TempDir(), "b.zip")
	if download(context.Background(), srv.URL, "", bad, int64(len(body)), strings.Repeat("0", 64)) == nil {
		t.Fatal("SHA-256 不对时应报错")
	}
	if fileExists(bad) || fileExists(bad+".part") {
		t.Fatal("SHA-256 不对的文件应删掉")
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCleanPreservesVersionedAssets(t *testing.T) {
	root := t.TempDir()
	r := &release{dist: filepath.Join(root, "dist", "v2.0.0"), version: "2.0.0", log: log.New(io.Discard, "", 0)}
	for _, version := range []string{"1.5.0", "2.0.0"} {
		dir := filepath.Join(root, "dist", "v"+version)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"ModbusAIStudio-" + version + "-Windows-x64.zip", "ModbusAIStudio-" + version + "-Windows-x64.zip.sha256", "release-" + version + ".md"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(version), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range []string{"ci-2.0.0", "gitee-2.0.0"} {
		if err := os.Mkdir(filepath.Join(r.dist, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.clean(); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1.5.0", "2.0.0"} {
		dir := filepath.Join(root, "dist", "v"+version)
		for _, name := range []string{"ModbusAIStudio-" + version + "-Windows-x64.zip", "ModbusAIStudio-" + version + "-Windows-x64.zip.sha256", "release-" + version + ".md"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Fatalf("%s should remain: %v", name, err)
			}
		}
	}
	for _, name := range []string{"ci-2.0.0", "gitee-2.0.0"} {
		if _, err := os.Stat(filepath.Join(r.dist, name)); !os.IsNotExist(err) {
			t.Fatalf("temporary directory %s should be removed: %v", name, err)
		}
	}
}

func TestReleaseDistUsesVersionDirectory(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "cmd", "modbus-ai")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "main.go"), []byte("package main\nvar version = \"2.0.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", "-b", "main", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(previous) })
	r, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.logFile.Close() })
	if want := filepath.Join(r.root, "dist", "v2.0.0"); r.dist != want {
		t.Fatalf("release.dist = %q, want %q", r.dist, want)
	}
}

func TestReleaseBranchForVersion(t *testing.T) {
	for _, tc := range []struct {
		branch, version string
		valid           bool
	}{
		{"main", "2.0.0", true},
		{"maintenance/v2.0", "2.0.1", true},
		{"maintenance/v1.5", "2.0.1", false},
		{"feat/versioned-builds", "2.0.0", false},
		{"", "2.0.0", false},
	} {
		if err := releaseBranchForVersion(tc.branch, tc.version); (err == nil) != tc.valid {
			t.Errorf("branch %q version %q: error %v, valid %v", tc.branch, tc.version, err, tc.valid)
		}
	}
}

func TestCheckPushedUsesMaintenanceBranch(t *testing.T) {
	head := strings.Repeat("a", 40)
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/git/ref/heads/") {
			seen = req.URL.Path
			io.WriteString(w, `{"object":{"sha":"`+head+`"}}`)
			return
		}
		if req.URL.Path == "/releases/latest" {
			io.WriteString(w, `{"tag_name":"v1.9.9"}`)
			return
		}
		http.NotFound(w, req)
	}))
	defer srv.Close()
	r := testRelease(t, "2.0.1")
	r.branch = "maintenance/v2.0"
	if err := r.checkPushed(context.Background(), &api{base: srv.URL}, head); err != nil {
		t.Fatal(err)
	}
	if seen != "/git/ref/heads/maintenance/v2.0" {
		t.Fatalf("checked %q", seen)
	}
}

func TestDispatchPackageUsesMaintenanceBranch(t *testing.T) {
	var ref string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/actions/workflows/package.yml/dispatches" {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Ref string `json:"ref"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		ref = body.Ref
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	r := testRelease(t, "2.0.1")
	r.branch = "maintenance/v2.0"
	if err := r.dispatchPackage(context.Background(), &api{base: srv.URL}); err != nil {
		t.Fatal(err)
	}
	if ref != r.branch {
		t.Fatalf("dispatched ref %q", ref)
	}
}

func TestWindowsOnlyUsesDedicatedWorkflow(t *testing.T) {
	head := strings.Repeat("a", 40)
	var dispatch bool
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requested = append(requested, req.URL.Path)
		switch req.URL.Path {
		case "/actions/workflows/package-windows.yml/runs":
			if req.URL.Query().Get("head_sha") != head {
				t.Error("wrong commit filter")
			}
			io.WriteString(w, `{"workflow_runs":[{"id":42,"status":"completed","conclusion":"success"}]}`)
		case "/actions/workflows/package-windows.yml/dispatches":
			var body struct {
				Ref    string            `json:"ref"`
				Inputs map[string]string `json:"inputs"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.Ref != "main" || body.Inputs["version"] != "2.8.3" {
				t.Errorf("dispatch: %+v", body)
			}
			dispatch = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected workflow request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	r := testRelease(t, "2.8.3")
	r.branch, r.windowsOnly = "main", true
	if err := r.dispatchPackage(context.Background(), &api{base: srv.URL}); err != nil {
		t.Fatal(err)
	}
	run, err := r.waitCI(context.Background(), &api{base: srv.URL}, head)
	if err != nil || run.ID != 42 || !dispatch {
		t.Fatalf("run=%+v dispatch=%v error=%v requests=%v", run, dispatch, err, requested)
	}
}

func TestWindowsOnlyRejectsFailedDedicatedWorkflow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/actions/runs/42/jobs" {
			io.WriteString(w, `{"total_count":1,"jobs":[{"conclusion":"failure"}]}`)
			return
		}
		if req.URL.Path != "/actions/workflows/package-windows.yml/runs" {
			t.Errorf("unexpected request: %s", req.URL.Path)
			http.NotFound(w, req)
			return
		}
		io.WriteString(w, `{"workflow_runs":[{"id":42,"status":"completed","conclusion":"failure"}]}`)
	}))
	defer srv.Close()
	r := testRelease(t, "2.8.3")
	r.windowsOnly = true
	if _, err := r.waitCI(context.Background(), &api{base: srv.URL}, strings.Repeat("a", 40)); err == nil {
		t.Fatal("accepted failed Windows workflow")
	}
}

func TestNormalWaitCIRequiresBothWorkflows(t *testing.T) {
	var seenTest, seenPackage bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/actions/workflows/test.yml/runs":
			seenTest = true
		case "/actions/workflows/package.yml/runs":
			seenPackage = true
		default:
			t.Errorf("unexpected request: %s", req.URL.Path)
			http.NotFound(w, req)
			return
		}
		io.WriteString(w, `{"workflow_runs":[{"id":1,"status":"completed","conclusion":"success"}]}`)
	}))
	defer srv.Close()
	r := testRelease(t, "2.8.3")
	if _, err := r.waitCI(context.Background(), &api{base: srv.URL}, strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	if !seenTest || !seenPackage {
		t.Fatalf("test=%v package=%v", seenTest, seenPackage)
	}
}

func TestGiteeBranchRef(t *testing.T) {
	r := testRelease(t, "2.0.1")
	r.branch = "maintenance/v2.0"
	if got := r.giteeBranchRef(); got != "refs/heads/maintenance/v2.0" {
		t.Fatalf("Gitee branch ref = %q", got)
	}
}

func TestOnlyInterruptedJobs(t *testing.T) {
	for _, tc := range []struct {
		second string
		total  int
		want   bool
	}{
		{"cancelled", 2, true}, {"timed_out", 2, true}, {"failure", 2, false}, {"success", 2, false}, {"cancelled", 3, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/actions/runs/42/jobs" || r.URL.Query().Get("filter") != "latest" {
				t.Error(r.URL)
			}
			fmt.Fprintf(w, `{"total_count":%d,"jobs":[{"conclusion":"success"},{"conclusion":"%s"}]}`, tc.total, tc.second)
		}))
		got := onlyInterruptedJobs(context.Background(), &api{base: srv.URL}, 42)
		srv.Close()
		if got != tc.want {
			t.Errorf("%+v got %t", tc, got)
		}
	}
}

func TestGiteeUsername(t *testing.T) {
	t.Setenv("GITEE_USERNAME", " ")
	if giteeUsername() == "" {
		t.Fatal("missing default username")
	}
	t.Setenv("GITEE_USERNAME", " contributor ")
	if giteeUsername() != "contributor" {
		t.Fatal("expected token owner's username")
	}
}
