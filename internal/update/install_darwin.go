//go:build darwin

package update

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// installDMG 挂载 DMG，把里面的 .app 复制到 app 旁边，再改名换掉 app。换下来的旧版本改名为 .app.old，
// 下次启动时删除（正在运行的程序还在用它）。
func installDMG(pkg, app string) error {
	release, err := acquireInstallLock(filepath.Dir(app))
	if err != nil {
		return err
	}
	needsRecovery := false
	defer func() {
		if !needsRecovery {
			release()
		}
	}()

	mount, err := os.MkdirTemp("", "modbus-ai-update-")
	if err != nil {
		return err
	}
	defer os.Remove(mount)
	if out, err := exec.Command("hdiutil", "attach", "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", mount, pkg).CombinedOutput(); err != nil {
		return fmt.Errorf("挂载安装包失败：%s", bytes.TrimSpace(out))
	}
	defer exec.Command("hdiutil", "detach", mount, "-force").Run()

	apps, _ := filepath.Glob(filepath.Join(mount, "*.app"))
	if len(apps) != 1 {
		return fmt.Errorf("安装包里应有一个 .app，找到 %d 个", len(apps))
	}
	info, err := os.Lstat(apps[0])
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("安装包内的 .app 不是有效目录：%s", apps[0])
	}
	if appInfo, err := os.Lstat(app); err == nil {
		if !appInfo.IsDir() || appInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("安装目标不是有效应用目录：%s", app)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	staged := app + ".new"
	if stInfo, err := os.Lstat(staged); err == nil {
		if stInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("暂存路径是符号链接，拒绝覆盖：%s", staged)
		}
		os.RemoveAll(staged)
	}
	if out, err := exec.Command("ditto", apps[0], staged).CombinedOutput(); err != nil {
		os.RemoveAll(staged)
		return fmt.Errorf("复制新版本失败（%s），可能没有写入 %s 的权限，请手动安装", bytes.TrimSpace(out), filepath.Dir(app))
	}
	exeInApp := filepath.Join(staged, "Contents", "MacOS", "modbus-ai")
	if exeInfo, err := os.Lstat(exeInApp); err != nil || !exeInfo.Mode().IsRegular() || exeInfo.Mode()&0o111 == 0 {
		os.RemoveAll(staged)
		return fmt.Errorf("安装包缺少有效可执行文件：%s", exeInApp)
	}
	// Ad-hoc signed builds rely on clearing quarantine after bundle checks until Developer ID signing is configured.
	exec.Command("xattr", "-dr", "com.apple.quarantine", staged).Run()

	old := app + oldSuffix
	lockPath := filepath.Join(filepath.Dir(app), installLockName)
	if oldInfo, err := os.Lstat(old); err == nil {
		if oldInfo.Mode()&os.ModeSymlink != 0 {
			os.RemoveAll(staged)
			return fmt.Errorf("旧备份路径是符号链接，拒绝删除：%s", old)
		}
		if _, appErr := os.Lstat(app); os.IsNotExist(appErr) {
			needsRecovery = true
			os.RemoveAll(staged)
			return fmt.Errorf("检测到待恢复备份 %s 且原程序 %s 不存在，请先手动恢复并删除锁目录 %s", old, app, lockPath)
		}
		if err := os.RemoveAll(old); err != nil {
			os.RemoveAll(staged)
			return fmt.Errorf("不能删除旧备份 %s：%w", old, err)
		}
	}
	if err := os.Rename(app, old); err != nil {
		os.RemoveAll(staged)
		return fmt.Errorf("不能替换 %s：%w", app, err)
	}
	if err := os.Rename(staged, app); err != nil {
		os.RemoveAll(staged)
		if rerr := os.Rename(old, app); rerr != nil {
			needsRecovery = true
			return fmt.Errorf("不能替换 %s：%v（回滚失败，请从 %s 手动恢复后删除锁目录 %s：%v）", app, err, old, lockPath, rerr)
		}
		return fmt.Errorf("不能替换 %s：%w", app, err)
	}
	return nil
}
