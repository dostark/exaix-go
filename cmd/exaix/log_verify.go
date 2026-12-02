package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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
	nullRowID                = "null" // how the pinned failure line names a row with a NULL id
	dbOption                 = "--db"
	dbOptionPrefix           = dbOption + "="
	verifyReportFormat       = "OK: %t\nRows checked: %d\nUnverifiable prefix: %d\nFirst broken row: %s\n"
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
func logVerifyWords() []string { return []string{exactlWord, logCommandWord, "verify"} }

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
		BusyTimeoutMs: schemas.DefaultSQLiteBusyTimeoutMs,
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
	if err = appendOutcome(ctx, store, result); err != nil {
		status := writeStoreFailure(stderr, err)
		// A broken chain is reported even when its outcome cannot be appended, so damage is never hidden.
		if result.OK {
			return status
		}
	}
	if !writeVerifyReport(stdout, result) {
		return exitFailure
	}
	if result.OK {
		return exitOK
	}
	return writeLine(stderr, integrityFailedPrefix+failedRow(result), exitInvalid)
}

// appendOutcome journals one verification result.
func appendOutcome(ctx context.Context, store l1.JournalAppender, result l0.JournalIntegrityResult) error {
	input, err := verifyOutcomeInput(result, time.Now())
	if err != nil {
		return err
	}
	_, err = store.AppendInputs(ctx, []l1.JournalInput{input})
	return err
}

// failedRow names the broken row as the pinned failure line does, which prints null for a NULL id.
func failedRow(result l0.JournalIntegrityResult) string {
	if result.FirstBrokenID == nil {
		return nullRowID
	}
	return firstBroken(result)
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
	if storeErr, ok := errors.AsType[*journalstore.StoreError](err); ok {
		return storeErr.Kind
	}
	// An outcome that cannot be built or linked is a failed write.
	return journalstore.StoreWriteFailed
}

func writeVerifyReport(stdout io.Writer, result l0.JournalIntegrityResult) bool {
	_, err := fmt.Fprintf(
		stdout, verifyReportFormat, result.OK, result.RowsChecked, result.UnhashedPrefix, firstBroken(result),
	)
	return err == nil
}

// firstBroken returns the cell for the broken row id. A row id comes from the file, so an id that could
// drive a terminal or forge a line is quoted.
func firstBroken(result l0.JournalIntegrityResult) string {
	if result.FirstBrokenID == nil {
		return emptyCell
	}
	id := *result.FirstBrokenID
	unprintable := func(char rune) bool { return !strconv.IsPrint(char) }
	if utf8.ValidString(id) && !strings.ContainsFunc(id, unprintable) {
		return id
	}
	return strconv.QuoteToASCII(id)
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
	payload, err := l1.MarshalJournalPayload(journalIntegrityPayload{
		RowsChecked: result.RowsChecked, UnhashedPrefix: result.UnhashedPrefix,
		FirstBrokenID: validText(result.FirstBrokenID), ExpectedHash: validText(result.ExpectedHash),
		ActualHash: validText(result.ActualHash),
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

// validText replaces each maximal invalid sequence with one U+FFFD, as the UTF-8 decoder that reads the
// stored text into a JavaScript string does.
func validText(value *string) *string {
	if value == nil || utf8.ValidString(*value) {
		return value
	}
	var out strings.Builder
	for rest := *value; rest != ""; {
		char, size := utf8.DecodeRuneInString(rest)
		if char == utf8.RuneError && size == 1 {
			size = invalidLength(rest)
		}
		out.WriteRune(char)
		rest = rest[size:]
	}
	return new(out.String())
}

// invalidLength is the length of the maximal subpart at the start of an invalid sequence: the lead byte and
// each following byte that could still complete a character.
func invalidLength(text string) int {
	length := 1
	for next := 2; next < utf8.UTFMax && next <= len(text) && !utf8.FullRuneInString(text[:next]); next++ {
		length = next
	}
	return length
}

// newUUID returns a version 4 UUID from the platform random source.
func newUUID() (string, error) {
	return newUUIDFromReader(rand.Reader)
}

func newUUIDFromReader(source io.Reader) (string, error) {
	var raw [uuidLength]byte
	if _, err := io.ReadFull(source, raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & uuidVersionClear) | uuidVersionBits
	raw[8] = (raw[8] & uuidVariantClear) | uuidVariantBits
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}
