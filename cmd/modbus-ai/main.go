// modbus-ai 是 Modbus AI Studio 桌面应用入口。
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"

	"modbus-ai-studio/internal/appstore"
	"modbus-ai-studio/internal/recorder"
	"modbus-ai-studio/internal/ui"
	"modbus-ai-studio/internal/update"
	"modbus-ai-studio/platform"
)

// version 在打包时用 -ldflags "-X main.version=…" 覆盖。
var version = "2.10.0"

type logWriter struct {
	store *appstore.Store
	warn  sync.Once
}

func (w *logWriter) Write(p []byte) (int, error) {
	n, err := w.store.Write(p)
	if err != nil {
		_, _ = os.Stderr.Write(p)
		w.warn.Do(func() {
			go platform.ShowStorageError("运行日志写入数据库失败，请检查磁盘空间及数据库文件权限：" + err.Error())
		})
	}
	return n, err
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		fmt.Println(version) // 不开窗口：打包后的冒烟测试用它确认程序能在本机架构上启动
		return
	}
	start := time.Now()
	platform.Setup()
	dataDir, dataErr := os.UserConfigDir()
	var store *appstore.Store
	if dataErr == nil {
		dataDir = filepath.Join(dataDir, "ModbusAIStudio")
		store, dataErr = appstore.Open(filepath.Join(dataDir, "app.sqlite3"))
	}
	if dataErr != nil {
		platform.ShowStorageError("应用数据库无法打开，程序无法启动：" + dataErr.Error())
		return
	} else {
		if err := store.ImportLegacyLog(filepath.Join(dataDir, "app.log")); err != nil {
			platform.ShowStorageError("旧日志导入失败，将在下次启动时重试：" + err.Error())
		}
		platform.SetLogOutput(&logWriter{store: store})
		defer func() {
			platform.SetLogOutput(os.Stderr)
			if err := store.Close(); err != nil {
				platform.ShowStorageError("关闭应用数据库失败：" + err.Error())
			}
		}()
	}
	update.Cleanup() // 删掉上次更新换下来的旧文件
	log.Printf("startup setup: %s", time.Since(start))
	go platform.PrewarmFonts()
	a := app.NewWithID(appID)
	ui.SetAppStore(store)
	a = ui.WrapApp(a)
	fyne.SetCurrentApp(a)
	log.Printf("startup app: %s", time.Since(start))
	platform.ConfigureApp(a)
	log.Printf("startup theme: %s", time.Since(start))
	// 全部收发记录存进本机 SQLite；打不开时照常运行，只是不记录
	path, err := recorder.DefaultPath()
	var rec *recorder.Recorder
	if err == nil {
		rec, err = recorder.OpenProduction(path)
	}
	ui.SetRecorder(rec, path, err)
	log.Printf("startup recorder: %s", time.Since(start))
	if err != nil {
		fmt.Fprintln(os.Stderr, "报文记录不可用：", err)
	} else {
		defer func() {
			if err := rec.Close(); err != nil {
				log.Printf("报文记录保存失败：%v", err)
			}
		}() // 退出前写完缓冲里的记录并报告保存失败
	}
	desktop := ui.NewDesktop(a, version)
	defer desktop.Shutdown() // 先关掉全部连接，再由上面的 defer 写完数据库缓冲
	ws := desktop.Open()
	ws.AutoCheckUpdate()
	debugStart(ws)
	log.Printf("startup window shown: %s", time.Since(start))
	fyne.Do(func() { log.Printf("startup first UI event: %s", time.Since(start)) })
	a.Run()
	log.Printf("startup exit: %s", time.Since(start))
}
