package main

import (
	"bytes"
	"context"
	"crypto/rand"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	logVerifyTimeout            = 30 * time.Second
	exitInvalid                 = 6
	logVerifyUsageText          = "usage: exactl log verify --db <path> [--checkpoint <file>]"
	storeErrorPrefix            = "journal store error: "
	integrityFailedPrefix       = "Journal integrity FAILED at row "
	integrityFailedReasonPrefix = "Journal integrity FAILED: "
	emptyCell                   = "-"
	nullRowID                   = "null" // how the pinned failure line names a row with a NULL id
	dbOption                    = "--db"
	checkpointOption            = "--checkpoint"
	verifyReportFormat          = "OK: %t\nRows checked: %d\nUnverifiable prefix: %d\nFirst broken row: %s\n" +
		"checkpoints: %d\npin: %s\n"
	journalVerifyActor               = "system"
	journalVerifyTarget              = "exactl-journal-verify"
	journalIntegrityVerified         = "journal.integrity.verified"
	journalIntegrityFailed           = "journal.integrity.failed"
	checkpointPinNone                = "none"
	checkpointPinVerified            = "verified"
	checkpointActionType             = "journal.checkpoint"
	checkpointReasonSignatureInvalid = "checkpoint_signature_invalid"
	checkpointReasonKeyChanged       = "checkpoint_key_changed"
	checkpointPinMissing             = "checkpoint_pin_missing"
	checkpointPinMismatch            = "checkpoint_pin_mismatch"
	uuidLength                       = 16
	uuidVersionBits                  = 0x40
	uuidVersionClear                 = 0x0f
	uuidVariantBits                  = 0x80
	uuidVariantClear                 = 0x3f
)

// logVerifyWords are the arguments that select the journal verification.
func logVerifyWords() []string { return []string{logCommandWord, "verify"} }

func isLogVerify(args []string) bool {
	words := logVerifyWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

type logVerifyOptions struct {
	path       string
	checkpoint string
}

// runLogVerify verifies one journal file and prints the pinned report.
// It is read-only and offline: it opens the admitted query connection and never appends a row.
// It exits 0 for an intact chain and checkpoints, 6 for a broken chain or checkpoint failure,
// 1 for a store failure and 2 for a usage error.
func runLogVerify(args []string, stdout, stderr io.Writer) int {
	return runLogVerifyWithReader(args, stdout, stderr, checkpointPinReader{})
}

func runLogVerifyWithReader(
	args []string, stdout, stderr io.Writer, reader checkpointPinReader,
) int {
	opts, ok := parseLogVerifyOptions(args)
	if !ok {
		return writeLine(stderr, logVerifyUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), logVerifyTimeout)
	defer cancel()
	store, err := journalstore.OpenQuery(ctx, opts.path, journalstore.QueryOptions{
		BusyTimeoutMs: schemas.DefaultSQLiteBusyTimeoutMs,
	})
	if err != nil {
		return writeStoreFailure(stderr, err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.ChainRows(ctx)
	if err != nil {
		return writeStoreFailure(stderr, err)
	}
	evaluation := evaluateLogJournal(rows, opts.checkpoint, reader)
	if !writeVerifyReport(stdout, evaluation.result, evaluation.checkpoints, evaluation.pinMode) {
		return exitFailure
	}
	if evaluation.result.OK {
		return exitOK
	}
	if evaluation.failureReason != "" {
		if evaluation.failureRow != "" {
			return writeLine(
				stderr, integrityFailedPrefix+evaluation.failureRow+": "+evaluation.failureReason, exitInvalid,
			)
		}
		return writeLine(stderr, integrityFailedReasonPrefix+evaluation.failureReason, exitInvalid)
	}
	return writeLine(stderr, integrityFailedPrefix+failedRow(evaluation.result), exitInvalid)
}

type logVerifyEvaluation struct {
	result        l0.JournalIntegrityResult
	checkpoints   int
	pinMode       string
	failureReason string
	failureRow    string
}

func evaluateLogJournal(
	rows []l1.JournalChainRow, checkpointPath string, reader checkpointPinReader,
) logVerifyEvaluation {
	evaluation := logVerifyEvaluation{
		result: l1.VerifyJournalChain(rows), checkpoints: countCheckpointRows(rows), pinMode: checkpointPinNone,
	}
	if !evaluation.result.OK {
		return evaluation
	}
	verifyLogCheckpointsAndPin(&evaluation, rows, checkpointPath, reader)
	if evaluation.failureReason != "" {
		evaluation.result.OK = false
	}
	return evaluation
}

func verifyLogCheckpointsAndPin(
	evaluation *logVerifyEvaluation, rows []l1.JournalChainRow, checkpointPath string,
	reader checkpointPinReader,
) {
	evaluation.failureReason, evaluation.failureRow = verifyJournalCheckpoints(rows)
	if evaluation.failureReason != "" || checkpointPath == "" {
		return
	}
	reason, row := verifyCheckpointPin(rows, checkpointPath, reader)
	if reason == "" {
		evaluation.pinMode = checkpointPinVerified
		return
	}
	evaluation.failureReason, evaluation.failureRow = reason, row
}

func parseLogVerifyOptions(args []string) (logVerifyOptions, bool) {
	parsed, ok := parseLogPathOptions(args, [2]string{dbOption, checkpointOption})
	if !ok || !parsed.seen[0] {
		return logVerifyOptions{}, false
	}
	return logVerifyOptions{path: parsed.values[0], checkpoint: parsed.values[1]}, true
}

type logPathOptions struct {
	values [2]string
	seen   [2]bool
}

func parseLogPathOptions(args []string, options [2]string) (logPathOptions, bool) {
	var parsed logPathOptions
	for len(args) > 0 {
		match, ok := takeLogPathOption(args, options)
		if !ok || parsed.seen[match.index] {
			return logPathOptions{}, false
		}
		parsed.values[match.index], parsed.seen[match.index], args = match.value, true, match.rest
	}
	return parsed, true
}

type logPathOptionMatch struct {
	index int
	value string
	rest  []string
}

func takeLogPathOption(args []string, options [2]string) (logPathOptionMatch, bool) {
	arg := args[0]
	for candidate, option := range options {
		if arg == option {
			if len(args) < 2 || args[1] == "" || isLogPathOption(args[1], options) {
				return logPathOptionMatch{}, false
			}
			return logPathOptionMatch{index: candidate, value: args[1], rest: args[2:]}, true
		}
		if attached, found := strings.CutPrefix(arg, option+"="); found {
			if attached == "" {
				return logPathOptionMatch{}, false
			}
			return logPathOptionMatch{index: candidate, value: attached, rest: args[1:]}, true
		}
	}
	return logPathOptionMatch{}, false
}

func isLogPathOption(arg string, options [2]string) bool {
	for _, option := range options {
		if arg == option || strings.HasPrefix(arg, option+"=") {
			return true
		}
	}
	return false
}

func countCheckpointRows(rows []l1.JournalChainRow) int {
	count := 0
	for _, row := range rows {
		if row.ActionType == checkpointActionType {
			count++
		}
	}
	return count
}

func decodeCheckpointPayload(payload string) (l0.Checkpoint, bool) {
	var checkpoint l0.Checkpoint
	if err := jsonv2.Unmarshal([]byte(payload), &checkpoint, jsonv2.RejectUnknownMembers(true)); err != nil {
		return l0.Checkpoint{}, false
	}
	return checkpoint, true
}

func verifyJournalCheckpoints(rows []l1.JournalChainRow) (reason, rowID string) {
	expectedKeyID := ""
	var expectedPublicKey []byte
	for index, row := range rows {
		if row.ActionType != checkpointActionType {
			continue
		}
		checkpoint, ok := decodeCheckpointPayload(row.Payload)
		if !ok || l0.VerifyCheckpoint(checkpoint) != nil {
			return checkpointReasonSignatureInvalid, displayRowID(row)
		}
		if !checkpointCoversEarlierRow(rows[:index], checkpoint) {
			return checkpointReasonSignatureInvalid, displayRowID(row)
		}
		if expectedKeyID == "" {
			expectedKeyID = checkpoint.KeyID
			expectedPublicKey = append([]byte(nil), checkpoint.PublicKey...)
		} else if checkpoint.KeyID != expectedKeyID || !bytes.Equal(checkpoint.PublicKey, expectedPublicKey) {
			return checkpointReasonKeyChanged, displayRowID(row)
		}
	}
	return "", ""
}

func checkpointCoversEarlierRow(earlier []l1.JournalChainRow, checkpoint l0.Checkpoint) bool {
	for _, row := range earlier {
		if row.ID == checkpoint.CoveredRowID && row.Sequence == checkpoint.Seq &&
			row.RowHash != nil && *row.RowHash == string(checkpoint.CoveredHead) {
			return true
		}
	}
	return false
}

func verifyCheckpointPin(
	rows []l1.JournalChainRow, pinPath string, reader checkpointPinReader,
) (reason, rowID string) {
	pin, err := reader.read(pinPath)
	if err != nil {
		return checkpointPinMismatch, ""
	}
	for _, row := range rows {
		if row.ActionType != checkpointActionType || row.ID != pin.RowID {
			continue
		}
		checkpoint, ok := decodeCheckpointPayload(row.Payload)
		if !ok || checkpoint.CoveredHead != pin.Head || checkpoint.KeyID != pin.KeyID ||
			!bytes.Equal(checkpoint.PublicKey, pin.PublicKey) || checkpoint.Seq != pin.Seq {
			return checkpointPinMismatch, displayRowID(row)
		}
		return "", ""
	}
	return checkpointPinMissing, ""
}

func displayRowID(row l1.JournalChainRow) string {
	if row.ID == "" || row.IDMissing {
		return emptyCell
	}
	return safeRowID(row.ID)
}

// appendOutcome is intentionally absent: log verify is read-only and never mutates the journal.

// failedRow names the broken row as the pinned failure line does, which prints null for a NULL id.
func failedRow(result l0.JournalIntegrityResult) string {
	if result.FirstBrokenID == nil {
		return nullRowID
	}
	return firstBroken(result)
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

func writeVerifyReport(stdout io.Writer, result l0.JournalIntegrityResult, checkpoints int, pin string) bool {
	_, err := fmt.Fprintf(
		stdout, verifyReportFormat, result.OK, result.RowsChecked, result.UnhashedPrefix,
		firstBroken(result), checkpoints, pin,
	)
	return err == nil
}

// firstBroken returns the cell for the broken row id. A row id comes from the file, so an id that could
// drive a terminal or forge a line is quoted.
func firstBroken(result l0.JournalIntegrityResult) string {
	if result.FirstBrokenID == nil {
		return emptyCell
	}
	return safeRowID(*result.FirstBrokenID)
}

func safeRowID(id string) string {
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
// It is retained only for fixture assertions; runLogVerify never calls it or writes rows.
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
