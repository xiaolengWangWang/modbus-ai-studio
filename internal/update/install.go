package update

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"modbus-ai-studio/internal/edition"
)

const (
	oldSuffix = ".old"           // 被替换下来的旧文件，下次启动时删除
	stageDir  = ".update-staged" // 解压新文件的临时目录，与程序在同一个磁盘上，改名才不会跨盘
	mainExe   = "ModbusAIStudio.exe"
)

var windowsBaseFiles = []string{
	mainExe, "README.txt", "LICENSE", "modbus-cli.exe", "VERSION.txt",
}

var windowsCompatFiles = []string{
	"opengl32.dll", "libgallium_wgl.dll", "Mesa-LICENSE.txt",
}

// The updater and backup cleanup must recognize the same Windows files.
// Older packages may also contain the CLI and VERSION.txt.
var windowsPackageFiles = append(slices.Clone(windowsBaseFiles), windowsCompatFiles...)

func allowedWindowsFile(name string, allowCompat bool) bool {
	if slices.Contains(windowsBaseFiles, name) {
		return true
	}
	return allowCompat && slices.Contains(windowsCompatFiles, name)
}

const installLockName = ".update-install-lock"

// Keep the reservation after an incomplete rollback. A subsequent installer
// or startup cleanup must not destroy evidence of an interrupted update.
func acquireInstallLock(dir string) (func(), error) {
	lock := filepath.Join(dir, installLockName)
	if err := os.Mkdir(lock, 0700); err != nil {
		return nil, fmt.Errorf("安装目录被占用或等待恢复（锁目录 %s，确认无其他更新进程并核对备份后可手动删除）：%w", lock, err)
	}
	return func() { _ = os.Remove(lock) }, nil
}

// installZip first stages the package, then renames the current files to
// .old so a running Windows executable can be replaced and rolled back.
func installZip(pkg, dir string) (string, error) {
	return installZipForEdition(pkg, dir, edition.Compat)
}

func installZipForEdition(pkg, dir string, allowCompat bool) (string, error) {
	release, err := acquireInstallLock(dir)
	if err != nil {
		return "", err
	}
	needsRecovery := false
	defer func() {
		if !needsRecovery {
			release()
		}
	}()
	z, err := zip.OpenReader(pkg)
	if err != nil {
		return "", fmt.Errorf("安装包不是 zip：%w", err)
	}
	defer z.Close()

	stage, err := os.MkdirTemp(dir, stageDir+"-")
	if err != nil {
		return "", fmt.Errorf("程序目录不能写入: %w", err)
	}
	defer func() {
		if !needsRecovery {
			_ = os.RemoveAll(stage)
		}
	}()

	var files []string
	const maxUncompressed = 512 << 20
	var total uint64
	var root string
	seen := map[string]bool{}
	if len(z.File) > 16 {
		return "", errors.New("安装包文件数量超出限制")
	}
	for _, f := range z.File {
		if strings.ContainsAny(f.Name, "\\:\x00") {
			return "", errors.New("安装包包含不安全路径")
		}
		if f.FileInfo().IsDir() {
			name := strings.TrimSuffix(f.Name, "/")
			if name == "" || name == "." || name == ".." || strings.Contains(name, "/") || (root != "" && root != name) {
				return "", errors.New("安装包目录不安全")
			}
			root = name
			continue
		}
		top, clean, ok := strings.Cut(f.Name, "/")
		if !ok || top == "" || top == "." || top == ".." || (root != "" && root != top) || !allowedWindowsFile(clean, allowCompat) || seen[clean] || !f.Mode().IsRegular() {
			return "", fmt.Errorf("安装包包含不允许的文件: %s", f.Name)
		}
		root = top
		seen[clean] = true
		if f.UncompressedSize64 > maxUncompressed-total {
			return "", errors.New("安装包解压大小超出限制")
		}
		total += f.UncompressedSize64
		dst := filepath.Join(stage, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		if err := extract(f, dst); err != nil {
			return "", err
		}
		files = append(files, filepath.FromSlash(clean))
	}
	if !seen[mainExe] {
		return "", fmt.Errorf("安装包里没有 %s", mainExe)
	}

	type moved struct{ target, old string }
	var done []moved
	rollback := func(cause error) error {
		for i := len(done) - 1; i >= 0; i-- {
			m := done[i]
			if err := os.Remove(m.target); err != nil && !os.IsNotExist(err) {
				needsRecovery = true
				cause = errors.Join(cause, fmt.Errorf("回滚删除 %s: %w", m.target, err))
				continue
			}
			if m.old != "" {
				if err := os.Rename(m.old, m.target); err != nil {
					needsRecovery = true
					cause = errors.Join(cause, fmt.Errorf("回滚恢复 %s（保留备份 %s）: %w", m.target, m.old, err))
				}
			}
		}
		if needsRecovery {
			cause = errors.Join(cause, fmt.Errorf("已保留恢复锁目录 %s 与暂存目录，请核对程序文件后手动恢复", filepath.Join(dir, installLockName)))
		}
		return cause
	}
	for _, rel := range files {
		target := filepath.Join(dir, rel)
		for p := filepath.Dir(rel); p != "."; p = filepath.Dir(p) {
			info, err := os.Lstat(filepath.Join(dir, p))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return "", rollback(err)
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return "", rollback(fmt.Errorf("不安全的安装目录: %s", p))
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", rollback(err)
		}
		m := moved{target: target}
		if _, err := os.Lstat(target + oldSuffix); err == nil {
			return "", rollback(fmt.Errorf("存在待恢复或未清理的旧备份: %s（若有多开实例请全部关闭后重启再更新）", target+oldSuffix))
		} else if !os.IsNotExist(err) {
			return "", rollback(err)
		}
		if info, err := os.Lstat(target); err == nil {
			if !info.Mode().IsRegular() {
				return "", rollback(fmt.Errorf("安装目标不是普通文件: %s", rel))
			}
			m.old = target + oldSuffix
			if err := os.Rename(target, m.old); err != nil {
				return "", rollback(err)
			}
		} else if !os.IsNotExist(err) {
			return "", rollback(err)
		}
		done = append(done, m)
		if err := os.Rename(filepath.Join(stage, rel), target); err != nil {
			return "", rollback(err)
		}
	}
	return filepath.Join(dir, mainExe), nil
}

func extract(f *zip.File, dst string) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	mode := os.FileMode(0o644)
	ext := strings.ToLower(filepath.Ext(dst))
	if ext == ".exe" || ext == ".dll" {
		mode = 0o755
	}
	w, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	n, err := io.Copy(w, io.LimitReader(r, int64(f.UncompressedSize64)+1))
	if err != nil || uint64(n) != f.UncompressedSize64 {
		w.Close()
		return errors.New("安装包解压长度不一致")
	}
	return w.Close()
}

// cleanupDir removes only known package backups with an existing regular target
// for the current Windows edition.
func cleanupDir(dir string) {
	cleanupDirForEdition(dir, edition.Compat)
}

func cleanupDirForEdition(dir string, allowCompat bool) {
	release, err := acquireInstallLock(dir)
	if err != nil {
		return
	}
	defer release()
	for _, name := range windowsPackageFiles {
		if !allowedWindowsFile(name, allowCompat) {
			continue
		}
		target := filepath.Join(dir, name)
		info, err := os.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		backup, err := os.Lstat(target + oldSuffix)
		if err == nil && backup.Mode().IsRegular() {
			os.Remove(target + oldSuffix)
		}
	}
}

// Restart 启动新安装的程序，env 是给它的环境变量（nil 表示和本进程相同）。调用方随后退出当前进程。
func Restart(target string, env []string) error {
	switch runtime.GOOS {
	case "windows":
		cmd := exec.Command(target)
		cmd.Dir = filepath.Dir(target)
		cmd.Env = env
		return cmd.Start()
	case "darwin":
		return exec.Command("open", "-n", target).Start()
	}
	return errors.ErrUnsupported
}
