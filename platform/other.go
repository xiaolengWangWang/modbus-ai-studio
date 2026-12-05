//go:build !windows

package platform

import (
	"fmt"
	"fyne.io/fyne/v2"
	"io"
	"log"
	"os"
)

// Setup 在 macOS 和 Linux 上不需要做什么：有控制台或系统日志，OpenGL 也都有。
func Setup()                          {}
func SetLogOutput(w io.Writer)        { log.SetOutput(w) }
func ShowStorageError(message string) { fmt.Fprintln(os.Stderr, message) }

func WorkArea() (int, int)  { return 0, 0 }
func ConfigureApp(app fyne.App) { applyCompactDesktopTheme(app, app.Settings().Theme()) }
