package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	logVerifyTimeout         = 30 * time.Second
	exitInvalid              = 6
	logVerifyUsageText       = "usage: exaix exactl log verify --db <path>"
	storeErrorPrefix         = "journal store error: "
	integrityFailedPrefix    = "Journal integrity FAILED at row "
	emptyCell                = "-"
	dbOption                 = "--db"
	dbOptionPrefix           = dbOption + "="
	verifyReportFormat       = "OK: %t\nRows checked: %d\nUnverifiable prefix: %d\nFirst broken row: %s\n"
	defaultBusyTimeoutMilli  = 5000
	journalVerifyActor       = "system"
	journalVerifyTarget      = "exactl-journal-verify"
	journalIntegrityVerified = "journal.integrity.verified"
	journalIntegrityFailed   = "journal.integrity.failed"
	uuidLength               = 16
	uuidVersionBits          = 0x40
	uuidVersionClear         = 0x0f
	uuidVariantBits          = 0x80
	uuidVariantClear         = 0x3f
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
		// The command reports through its output and exit status, so stderr holds one line.
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return writeStoreFailure(stderr, err)
	}
	defer func() { _ = store.Close() }()
	if err = store.CheckSchema(ctx); err != nil {
		return writeStoreFailure(stderr, err)
	}
	rows, err := store.ChainRows(ctx)
	if err != nil {
		return writeStoreFailure(stderr, err)
	}
	result := l1.VerifyJournalChain(rows)
	input, err := verifyOutcomeInput(result, time.Now())
	if err != nil {
		return writeLine(stderr, storeErrorPrefix+string(journalstore.StoreWriteFailed), exitFailure)
	}
	if _, err = store.AppendInputs(ctx, []l1.JournalInput{input}); err != nil {
		return writeStoreFailure(stderr, err)
	}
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
	return writeLine(stderr, storeErrorPrefix+string(storeFailureKind(err)), exitFailure)
}

func storeFailureKind(err error) journalstore.StoreErrorKind {
	if errors.Is(err, l1.ErrInvalidJournalInput) {
		return journalstore.StoreWriteFailed
	}
	return journalstore.KindOf(err)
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

// journalIntegrityPayload is the pinned outcome payload in its fixed key order.
type journalIntegrityPayload struct {
	RowsChecked    int64   `json:"rows_checked"`
	UnhashedPrefix int64   `json:"unhashed_prefix"`
	FirstBrokenID  *string `json:"first_broken_id"`
	ExpectedHash   *string `json:"expected_hash"`
	ActualHash     *string `json:"actual_hash"`
}

// verifyOutcomeInput builds the journal.integrity outcome row for one verification result.
func verifyOutcomeInput(result l0.JournalIntegrityResult, now time.Time) (l1.JournalInput, error) {
	id, err := newUUID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	trace, err := newUUID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	payload, err := json.Marshal(journalIntegrityPayload{
		RowsChecked: result.RowsChecked, UnhashedPrefix: result.UnhashedPrefix,
		FirstBrokenID: result.FirstBrokenID, ExpectedHash: result.ExpectedHash, ActualHash: result.ActualHash,
	})
	if err != nil {
		return l1.JournalInput{}, err
	}
	action := journalIntegrityVerified
	if !result.OK {
		action = journalIntegrityFailed
	}
	target := journalVerifyTarget
	return l1.JournalInput{
		ID: id, TraceID: trace, Actor: journalVerifyActor, ActionType: action, Target: &target,
		Payload: payload, CostUSD: schemas.Absent[float64](), Timestamp: now,
	}, nil
}

// newUUID returns a version 4 UUID from the platform random source.
func newUUID() (string, error) {
	var raw [uuidLength]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & uuidVersionClear) | uuidVersionBits
	raw[8] = (raw[8] & uuidVariantClear) | uuidVariantBits
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}
