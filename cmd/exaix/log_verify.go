package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	logVerifyTimeout        = 30 * time.Second
	exitInvalid             = 6
	logVerifyUsageText      = "usage: exaix exactl log verify --db <path>"
	storeErrorPrefix        = "journal store error: "
	integrityFailedPrefix   = "Journal integrity FAILED at row "
	emptyCell               = "-"
	dbOption                = "--db"
	dbOptionPrefix          = dbOption + "="
	verifyReportFormat      = "OK: %t\nRows checked: %d\nUnverifiable prefix: %d\nFirst broken row: %s\n"
	defaultBusyTimeoutMilli = 5000
)

// logVerifyWords are the arguments that select the journal verification.
func logVerifyWords() []string { return []string{exactlWord, "log", "verify"} }

func isLogVerify(args []string) bool {
	words := logVerifyWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

// runLogVerify verifies one journal file and prints the pinned report.
// It exits 0 for an intact chain, 6 for a broken one, 1 for a store failure and 2 for a usage error.
func runLogVerify(args []string, stdout, stderr io.Writer) int {
	path, ok := logVerifyPath(args)
	if !ok {
		return writeLine(stderr, logVerifyUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), logVerifyTimeout)
	defer cancel()
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode:   leaf.SqliteJournalWAL,
		ForeignKeys:   true,
		BusyTimeoutMs: defaultBusyTimeoutMilli,
	})
	if err != nil {
		return writeStoreFailure(stderr, err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.ChainRows(ctx)
	if err != nil {
		return writeStoreFailure(stderr, err)
	}
	result := l1.VerifyJournalChain(rows)
	if !writeVerifyReport(stdout, result) {
		return exitFailure
	}
	if result.OK {
		return exitOK
	}
	return writeLine(stderr, integrityFailedPrefix+firstBroken(result), exitInvalid)
}

// logVerifyPath accepts one --db option with a non-empty value.
func logVerifyPath(args []string) (string, bool) {
	if len(args) == 2 && args[0] == dbOption && args[1] != "" {
		return args[1], true
	}
	if len(args) == 1 && len(args[0]) > len(dbOptionPrefix) && args[0][:len(dbOptionPrefix)] == dbOptionPrefix {
		return args[0][len(dbOptionPrefix):], true
	}
	return "", false
}

func writeStoreFailure(stderr io.Writer, err error) int {
	return writeLine(stderr, storeErrorPrefix+string(journalstore.KindOf(err)), exitFailure)
}

func writeVerifyReport(stdout io.Writer, result l0.JournalIntegrityResult) bool {
	brokenRow := emptyCell
	if result.FirstBrokenID != nil {
		brokenRow = *result.FirstBrokenID
	}
	_, err := fmt.Fprintf(
		stdout, verifyReportFormat, result.OK, result.RowsChecked, result.UnhashedPrefix, brokenRow,
	)
	return err == nil
}

func firstBroken(result l0.JournalIntegrityResult) string {
	if result.FirstBrokenID == nil {
		return emptyCell
	}
	return *result.FirstBrokenID
}
