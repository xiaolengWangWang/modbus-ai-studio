package recorder

import (
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// StrictPragmas 在进程内所有连接打开前启用，拒绝多语句 _pragma DSN。
func init() { sqlite.StrictPragmas(true) }

// 全平台统一使用 modernc.org/sqlite：纯 Go，无 CGO；桌面、Web 和 CLI 使用同一驱动与数据库格式。
const driverName = "sqlite"

// writeDSN 是读写连接：外键、WAL、忙时最多等 5 秒。
func writeDSN(path string) string {
	return fileURI(path) + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
}

// readDSN 是只读连接，查询历史文件时不影响正在写的连接。
func readDSN(path string) string {
	return fileURI(path) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
}

// isFull 表示文件已到 max_page_count 上限，需要换下一个文件。
func isBusy(err error) bool {
	var e *sqlite.Error
	if !errors.As(err, &e) { return false }
	code := e.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

func isFull(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_FULL
}
