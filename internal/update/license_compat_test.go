package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallZipAllowsAndCleansStandaloneLicense(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, mainExe), []byte("old exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "LICENSE"), []byte("old license"), 0o644); err != nil {
		t.Fatal(err)
	}

	pkg := filepath.Join(t.TempDir(), "compat-license.zip")
	writeZip(t, pkg, map[string]string{
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/" + mainExe:           "new exe",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/README.txt":           "new readme",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/VERSION.txt":          "3.2.0",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/LICENSE":              "MIT License",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/modbus-cli.exe":       "cli",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/opengl32.dll":         "gl",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/libgallium_wgl.dll":   "gallium",
		"ModbusAIStudio-3.2.0-Windows-x64-Compat/Mesa-LICENSE.txt":     "Mesa MIT",
	})

	if _, err := installZipForEdition(pkg, dir, true); err != nil {
		t.Fatalf("compat installZip rejected archive with standalone LICENSE: %v", err)
	}
	if _, err := installZipForEdition(pkg, t.TempDir(), false); err == nil {
		t.Fatal("standard edition must reject compat Mesa files")
	}
	if got := readFile(t, filepath.Join(dir, "LICENSE")); got != "MIT License" {
		t.Fatalf("LICENSE content = %q, want %q", got, "MIT License")
	}
	if got := readFile(t, filepath.Join(dir, "LICENSE"+oldSuffix)); got != "old license" {
		t.Fatalf("LICENSE backup = %q, want %q", got, "old license")
	}

	cleanupDir(dir)
	if _, err := os.Stat(filepath.Join(dir, "LICENSE"+oldSuffix)); !os.IsNotExist(err) {
		t.Fatalf("LICENSE backup was not cleaned up: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "LICENSE")); got != "MIT License" {
		t.Fatalf("cleanup modified LICENSE: %q", got)
	}

	bad := filepath.Join(t.TempDir(), "bad.zip")
	writeZip(t, bad, map[string]string{
		"ModbusAIStudio-3.2.0-Windows-x64/" + mainExe:    "new exe",
		"ModbusAIStudio-3.2.0-Windows-x64/LICENSE":       "MIT License",
		"ModbusAIStudio-3.2.0-Windows-x64/workspace.json": "unexpected",
	})
	if _, err := installZip(bad, t.TempDir()); err == nil {
		t.Fatal("archive with disallowed file was accepted")
	}
}
