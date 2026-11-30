// Command modernc is the minimal modernc.org/sqlite build for the size check.
//
// Boundary: tool. It links the driver and opens one in-memory database.
package main

import (
	"context"
	"database/sql"

	_ "modernc.org/sqlite"
)

func main() {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		panic(err)
	}
	defer func() { _ = db.Close() }()
	_ = db.PingContext(context.Background())
}
