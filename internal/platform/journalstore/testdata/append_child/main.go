// Command append_child appends one row inside a write transaction and signals before COMMIT.
//
// Boundary: tool. It waits for no barrier; the parent kills it on the signal.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const pause = 30 * time.Second

func main() {
	database := flag.String("db", "", "journal path")
	id := flag.String("id", "", "row id")
	flag.Parse()
	if *database == "" || *id == "" {
		fmt.Fprintln(os.Stderr, "usage: append_child -db <path> -id <row>")
		os.Exit(1)
	}
	store, err := journalstore.Open(*database, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer func() { _ = store.Close() }()
	input := l1.JournalInput{
		ID: *id, TraceID: "trace-crash", Actor: "system", ActionType: "test.action",
		Payload: []byte("{}"), Timestamp: time.Now(),
	}
	_, err = store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		if appendErr := tx.AppendInputs([]l1.JournalInput{input}); appendErr != nil {
			return appendErr
		}
		if _, writeErr := os.Stdout.Write([]byte{1}); writeErr != nil {
			return writeErr
		}
		time.Sleep(pause)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
