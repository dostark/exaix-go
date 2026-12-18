package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	logCheckpointUsageText     = "usage: exactl log checkpoint export --db <path> --out <file>"
	logCheckpointErrorPrefix   = "log checkpoint error: "
	logCheckpointFileExists    = "file_exists"
	logCheckpointWriteFailed   = "write_failed"
	outOption                  = "--out"
	logCheckpointExportTimeout = 30 * time.Second
	checkpointPinMode          = os.FileMode(0o600)
	maxCheckpointPinBytes      = 4096
)

var errCheckpointPinMissing = errors.New(checkpointPinMissing)

func logCheckpointExportWords() []string {
	return []string{logCommandWord, "checkpoint", "export"}
}

func isLogCheckpointExport(args []string) bool {
	words := logCheckpointExportWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parseLogCheckpointExportOptions(args []string) (logCheckpointExportOptions, bool) {
	parsed, ok := parseLogPathOptions(args, [2]string{dbOption, outOption})
	if !ok || !parsed.seen[0] || !parsed.seen[1] {
		return logCheckpointExportOptions{}, false
	}
	return logCheckpointExportOptions{path: parsed.values[0], out: parsed.values[1]}, true
}

type logCheckpointExportOptions struct {
	path string
	out  string
}

// checkpointPinReader reads one exported checkpoint pin JSON file.
type checkpointPinReader struct {
	beforeOpen func()
}

// readCheckpointPin reads one exported checkpoint pin JSON file.
func readCheckpointPin(path string) (l0.CheckpointPin, error) {
	return (checkpointPinReader{}).read(path)
}

func (r checkpointPinReader) read(path string) (l0.CheckpointPin, error) {
	listed, err := os.Stat(path)
	if err != nil {
		return l0.CheckpointPin{}, err
	}
	if !listed.Mode().IsRegular() {
		return l0.CheckpointPin{}, errors.New("invalid checkpoint pin")
	}
	if r.beforeOpen != nil {
		r.beforeOpen()
	}
	// #nosec G304 -- The operator-selected pin path is checked as a regular file for this bounded read.
	file, err := os.OpenFile(path, os.O_RDONLY|checkpointPinOpenFlags, 0)
	if err != nil {
		return l0.CheckpointPin{}, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return l0.CheckpointPin{}, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(listed, opened) {
		_ = file.Close()
		return l0.CheckpointPin{}, errors.New("invalid checkpoint pin")
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxCheckpointPinBytes+1))
	if err != nil {
		return l0.CheckpointPin{}, err
	}
	if len(data) > maxCheckpointPinBytes {
		return l0.CheckpointPin{}, errors.New("invalid checkpoint pin")
	}
	return decodeCheckpointPin(data)
}

func decodeCheckpointPin(data []byte) (l0.CheckpointPin, error) {
	var pin l0.CheckpointPin
	if err := jsonv2.Unmarshal(data, &pin, jsonv2.RejectUnknownMembers(true)); err != nil {
		return l0.CheckpointPin{}, err
	}
	if pin.RowID == "" || pin.KeyID == "" || len(pin.PublicKey) != ed25519.PublicKeySize || pin.Seq <= 0 {
		return l0.CheckpointPin{}, errors.New("invalid checkpoint pin")
	}
	if _, err := leaf.ParseDigest(string(pin.Head)); err != nil {
		return l0.CheckpointPin{}, errors.New("invalid checkpoint pin")
	}
	return pin, nil
}

// exportLatestCheckpoint writes the latest checkpoint row pin to outPath with mode 0600 and no replace.
func exportLatestCheckpoint(ctx context.Context, journalPath, outPath string) error {
	store, err := journalstore.OpenQuery(ctx, journalPath, journalstore.QueryOptions{
		BusyTimeoutMs: schemas.DefaultSQLiteBusyTimeoutMs,
	})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	rows, err := store.ChainRows(ctx)
	if err != nil {
		return err
	}
	latest := -1
	for index := range rows {
		if rows[index].ActionType == checkpointActionType {
			latest = index
		}
	}
	if latest < 0 {
		return errCheckpointPinMissing
	}
	row := rows[latest]
	if row.ID == "" || row.IDMissing {
		return errors.New("invalid checkpoint row")
	}
	checkpoint, ok := decodeCheckpointPayload(row.Payload)
	if !ok {
		return l0.ErrCheckpointInvalid
	}
	pin := l0.CheckpointPin{
		RowID: row.ID, Head: checkpoint.CoveredHead, KeyID: checkpoint.KeyID,
		PublicKey: checkpoint.PublicKey, Seq: checkpoint.Seq,
	}
	data, err := json.Marshal(pin)
	if err != nil {
		return err
	}
	// #nosec G304 -- The operator-selected export path is created exclusively with mode 0600.
	file, err := os.OpenFile(outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, checkpointPinMode)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(outPath)
		return err
	}
	if err = file.Close(); err != nil {
		_ = os.Remove(outPath)
		return err
	}
	return nil
}

func runLogCheckpointExport(args []string, _, stderr io.Writer) int {
	opts, ok := parseLogCheckpointExportOptions(args)
	if !ok {
		return writeLine(stderr, logCheckpointUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), logCheckpointExportTimeout)
	defer cancel()
	err := exportLatestCheckpoint(ctx, opts.path, opts.out)
	if err == nil {
		return exitOK
	}
	switch {
	case errors.Is(err, errCheckpointPinMissing):
		return writeLine(stderr, logCheckpointErrorPrefix+checkpointPinMissing, exitFailure)
	case errors.Is(err, os.ErrExist):
		return writeLine(stderr, logCheckpointErrorPrefix+logCheckpointFileExists, exitFailure)
	case errors.Is(err, l0.ErrCheckpointInvalid):
		return writeLine(stderr, logCheckpointErrorPrefix+checkpointReasonSignatureInvalid, exitFailure)
	default:
		if _, isStore := errors.AsType[*journalstore.StoreError](err); isStore {
			return writeStoreFailure(stderr, err)
		}
		return writeLine(stderr, logCheckpointErrorPrefix+logCheckpointWriteFailed, exitFailure)
	}
}
