package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnpackWindowsLicenseCompatibility(t *testing.T) {
	readmeWithLicense := goodReadme + "\r\n---\r\n\r\nMIT License\r\n\r\nPermission is hereby granted, free of charge.\r\nTHE SOFTWARE IS PROVIDED \"AS IS\".\r\n"

	t.Run("standard/readme-license", func(t *testing.T) {
		top := "ModbusAIStudio-1.2.3-Windows-x64/"
		pkg := filepath.Join(t.TempDir(), "ModbusAIStudio-1.2.3-Windows-x64.zip")
		writeZip(t, pkg, map[string]string{
			top + "ModbusAIStudio.exe": "MZ",
			top + "README.txt":         readmeWithLicense,
		})
		out := t.TempDir()
		if err := unpackWindows(pkg, "1.2.3", out); err != nil {
			t.Fatalf("standard readme-license rejected: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(out, "README.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "Permission is hereby granted") {
			t.Fatal("MIT license text was not preserved in README.txt")
		}
	})

	t.Run("standard/optional-standalone-license", func(t *testing.T) {
		top := "ModbusAIStudio-1.2.3-Windows-x64/"
		pkg := filepath.Join(t.TempDir(), "ModbusAIStudio-1.2.3-Windows-x64.zip")
		writeZip(t, pkg, map[string]string{
			top + "ModbusAIStudio.exe": "MZ",
			top + "README.txt":         goodReadme,
			top + "LICENSE":            "MIT License\n",
		})
		out := t.TempDir()
		if err := unpackWindows(pkg, "1.2.3", out); err != nil {
			t.Fatalf("standard optional LICENSE rejected: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(out, "LICENSE"))
		if err != nil || string(got) != "MIT License\n" {
			t.Fatalf("LICENSE not extracted cleanly: %q, err=%v", got, err)
		}
	})

	t.Run("compat/optional-standalone-license-and-mesa", func(t *testing.T) {
		top := "ModbusAIStudio-1.2.3-Windows-x64-Compat/"
		pkg := filepath.Join(t.TempDir(), "ModbusAIStudio-1.2.3-Windows-x64-Compat.zip")
		writeZip(t, pkg, map[string]string{
			top + "ModbusAIStudio.exe": "MZ",
			top + "README.txt":         readmeWithLicense,
			top + "opengl32.dll":       "MZ",
			top + "libgallium_wgl.dll": "MZ",
			top + "Mesa-LICENSE.txt":   "Mesa MIT",
			top + "LICENSE":            "MIT License\n",
		})
		out := t.TempDir()
		if err := unpackWindows(pkg, "1.2.3", out); err != nil {
			t.Fatalf("compat optional LICENSE rejected: %v", err)
		}
		for name, want := range map[string]string{"LICENSE": "MIT License\n", "Mesa-LICENSE.txt": "Mesa MIT"} {
			got, err := os.ReadFile(filepath.Join(out, name))
			if err != nil || string(got) != want {
				t.Fatalf("%s = %q, err=%v", name, got, err)
			}
		}
	})

	t.Run("rejects-unknown-extra-file", func(t *testing.T) {
		top := "ModbusAIStudio-1.2.3-Windows-x64/"
		pkg := filepath.Join(t.TempDir(), "ModbusAIStudio-1.2.3-Windows-x64.zip")
		writeZip(t, pkg, map[string]string{
			top + "ModbusAIStudio.exe": "MZ",
			top + "README.txt":         goodReadme,
			top + "LICENSE":            "MIT License\n",
			top + "extra.txt":          "unexpected",
		})
		if err := unpackWindows(pkg, "1.2.3", t.TempDir()); err == nil {
			t.Fatal("unknown extra file was accepted")
		}
	})
}
