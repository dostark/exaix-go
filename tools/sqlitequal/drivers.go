package main

import (
	"runtime/debug"
	"strconv"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "modernc.org/sqlite"
)

// driverSpec names one CGO-free driver and its qualification command package.
type driverSpec struct {
	Module  string
	Version string
	Name    string // database/sql driver name
	Slug    string // cmd package under tools/sqlitequal
}

// drivers is the measured set. Runtime checks run on linux/amd64 only.
var drivers = []driverSpec{
	{
		Module:  "modernc.org/sqlite",
		Version: "v1.63.0",
		Name:    "sqlite",
		Slug:    "modernc",
	},
	{
		Module:  "github.com/ncruces/go-sqlite3",
		Version: "v0.38.1",
		Name:    "sqlite3",
		Slug:    "ncruces",
	},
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
