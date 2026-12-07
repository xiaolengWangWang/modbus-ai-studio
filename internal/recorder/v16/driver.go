package v16

import "modernc.org/sqlite"

// StrictPragmas must be enabled before any v1.6 database connection is opened.
func init() {
	sqlite.StrictPragmas(true)
}

const driverName = "sqlite"
