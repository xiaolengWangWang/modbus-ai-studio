package appstore

import (
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// StrictPragmas 在进程内所有连接打开前启用，拒绝多语句 _pragma DSN。
func init() { sqlite.StrictPragmas(true) }

// 全平台统一使用 modernc.org/sqlite：纯 Go、无需 CGO，与报文库共用同一 SQLite 引擎。
const driverName = "sqlite"

func writeDSN(path string) string {
	return fileURI(path) + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
}

func readDSN(path string) string {
	return fileURI(path) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
}

func isFull(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_FULL
}
