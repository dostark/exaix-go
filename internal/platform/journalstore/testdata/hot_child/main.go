// Command hot_child spills an uncommitted rollback-journal transaction to the database file and signals.
//
// Boundary: tool. The parent kills it on the signal, which leaves a hot rollback journal.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	spillRows = 3000
	rowBytes  = 900
	pause     = 30 * time.Second
	insert    = "INSERT INTO activity (id, trace_id, actor, action_type, payload) VALUES (?, 't', 'a', 'x', ?)"
)

func main() {
	database := flag.String("db", "", "journal path")
	flag.Parse()
	if err := spill(context.Background(), *database); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func spill(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(DELETE)&_pragma=cache_size(5)")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// A schema change in the transaction leaves the schema page half written, as a migration crash does.
	if _, err = tx.ExecContext(ctx, "CREATE TABLE half_written (x)"); err != nil {
		return err
	}
	payload := strings.Repeat("z", rowBytes)
	for index := range spillRows {
		if _, err = tx.ExecContext(ctx, insert, "uncommitted-"+strconv.Itoa(index), payload); err != nil {
			return err
		}
	}
	if _, err = os.Stdout.Write([]byte{1}); err != nil {
		return err
	}
	time.Sleep(pause)
	return fmt.Errorf("the parent did not kill the writer")
}
