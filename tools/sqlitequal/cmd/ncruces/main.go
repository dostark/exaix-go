// Command ncruces is the minimal ncruces/go-sqlite3 build for the size check.
//
// Boundary: tool. It links the driver and opens one in-memory database.
package main

import (
	"context"
	"database/sql"

	_ "github.com/ncruces/go-sqlite3/driver"
)

func main() {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		panic(err)
	}
	defer func() { _ = db.Close() }()
	_ = db.PingContext(context.Background())
}
