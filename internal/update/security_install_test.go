package update

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallRejectsUnsafeArchive(t *testing.T) {
	for _, name := range []string{"root/../outside", "root/..\\outside", "root/drive:bad"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			pkg := filepath.Join(dir, "test.zip")
			f, err := os.Create(pkg)
			if err != nil { t.Fatal(err) }
			z := zip.NewWriter(f)
			for _, entry := range []string{"root/"+mainExe, name} {
				w, err := z.Create(entry)
				if err != nil { t.Fatal(err) }
				if _, err := w.Write([]byte("test")); err != nil { t.Fatal(err) }
			}
			if err := z.Close(); err != nil { t.Fatal(err) }
			if err := f.Close(); err != nil { t.Fatal(err) }
			if _, err := installZip(pkg, dir); err == nil { t.Fatal("unsafe archive accepted") }
		})
	}
}
