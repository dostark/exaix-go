package main

import (
	"errors"
	"runtime/debug"
	"strconv"

	"github.com/ncruces/go-sqlite3"
	_ "github.com/ncruces/go-sqlite3/driver" // Registers sqlite3.
	"modernc.org/sqlite"                     // Registers sqlite.
)

const (
	filePerm = 0o600
	dirPerm  = 0o750
	// The primary SQLITE_BUSY result code, and the mask that strips an extended code.
	busyCode    = 5
	primaryMask = 0xff
)

// driverSpec names one CGO-free driver and its qualification command package.
type driverSpec struct {
	Module  string
	Version string
	Name    string // database/sql driver name
	Slug    string // cmd package under tools/sqlitequal
}

// drivers is the measured set. Runtime checks run on linux/amd64 only.
func drivers() []driverSpec {
	return []driverSpec{
		{Module: "modernc.org/sqlite", Version: "v1.63.0", Name: "sqlite", Slug: "modernc"},
		{Module: "github.com/ncruces/go-sqlite3", Version: "v0.38.1", Name: "sqlite3", Slug: "ncruces"},
	}
}

// isBusy reports the busy result code of either driver.
func isBusy(err error) bool {
	if modernc, ok := errors.AsType[*sqlite.Error](err); ok {
		return modernc.Code()&primaryMask == busyCode
	}
	return errors.Is(err, sqlite3.BUSY)
}

// dsn builds the connection contract for one database file.
// Every setting is in the DSN, so it applies to each pooled connection.
func dsn(path string, busyMs int) string {
	return "file:" + path +
		"?_txlock=immediate" +
		"&_pragma=busy_timeout(" + strconv.Itoa(busyMs) + ")" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(FULL)" +
		"&_pragma=trusted_schema(0)"
}

// moduleVersion reads the version of a dependency from the build info.
func moduleVersion(module, fallback string) string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return fallback
	}
	for _, dep := range info.Deps {
		if dep.Path == module {
			return dep.Version
		}
	}
	return fallback
}
