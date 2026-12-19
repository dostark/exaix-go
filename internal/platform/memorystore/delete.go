package memorystore

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	defaultDeleteReason = "soft_delete_requested"
	globalLearningsPath = "Global/learnings.json"
	globalDirPath       = "Global"
	tempFilePrefix      = ".tmp-"
	tempRandomBytes     = 8
	memoryFileMode      = 0o600

	rawStatusKey       = "status"
	rawDeletedAtKey    = "deleted_at"
	rawDeleteReasonKey = "delete_reason"
	rawDescriptionKey  = "description"
	rawReferencesKey   = "references"
	rawIDKey           = "id"
	rawLearningsKey    = "learnings"
	deletedStatus      = "deleted"
)

// ErrEntryNotFound reports a memory entry id that does not exist in the canonical files.
var ErrEntryNotFound = errors.New("memory entry not found")

// Delete writes the durable tombstone into Global/learnings.json and removes the entry from search.
func (s *Store) Delete(ctx context.Context, id, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ErrEntryNotFound
	}
	if reason == "" {
		reason = defaultDeleteReason
	}
	data, err := readOptionalFile(s.root, globalLearningsPath)
	if err != nil {
		return err
	}
	if data == nil {
		return ErrEntryNotFound
	}
	document, err := decodeRawGlobal(data)
	if err != nil {
		return err
	}
	target := findRawLearning(document, id)
	if target == nil {
		return ErrEntryNotFound
	}
	now := s.now().UTC().Format(timestampLayout)
	target[rawStatusKey] = deletedStatus
	target[rawDeletedAtKey] = now
	target[rawDeleteReasonKey] = reason
	target[rawDescriptionKey] = ""
	target[rawReferencesKey] = []any{}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if encodeErr := encoder.Encode(document); encodeErr != nil {
		return encodeErr
	}
	updated := bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	if _, err = schemas.DecodeGlobalMemory(updated, schemas.DefaultLimits()); err != nil {
		return err
	}
	if err := writeRootFile(s.root, globalLearningsPath, updated); err != nil {
		return err
	}
	return s.removeIndexEligibility(ctx, id, now, reason)
}

func decodeRawGlobal(data []byte) (map[string]any, error) {
	var document map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("trailing JSON data")
		}
		return nil, err
	}
	if _, ok := document[rawLearningsKey].([]any); !ok {
		return nil, ErrEntryNotFound
	}
	return document, nil
}

func findRawLearning(document map[string]any, id string) map[string]any {
	learnings, _ := document[rawLearningsKey].([]any)
	for _, item := range learnings {
		learning, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if value, _ := learning[rawIDKey].(string); value == id {
			return learning
		}
	}
	return nil
}

func (s *Store) removeIndexEligibility(ctx context.Context, id, deletedAt, reason string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var rowid int64
	err = tx.QueryRowContext(ctx, "SELECT rowid FROM main.memory_entries WHERE id = ?", id).Scan(&rowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM main.memory_fts WHERE rowid = ?", rowid); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx,
		"UPDATE main.memory_entries SET status = 'deleted', body = '', deleted_at = ?, delete_reason = ? "+
			"WHERE rowid = ?", deletedAt, reason, rowid); err != nil {
		return err
	}
	return tx.Commit()
}

type tombstoneRow struct {
	id           string
	deletedAt    string
	deleteReason string
}

func (s *Store) reconcileDeleted(ctx context.Context) error {
	if s.root == nil {
		return nil
	}
	data, err := readOptionalFile(s.root, globalLearningsPath)
	if err != nil {
		return err
	}
	if data == nil {
		return nil
	}
	document, err := decodeRawGlobal(data)
	if err != nil {
		return err
	}
	tombstones := rawTombstones(document)
	if len(tombstones) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, tombstone := range tombstones {
		var rowid int64
		err = tx.QueryRowContext(ctx, "SELECT rowid FROM main.memory_entries WHERE id = ?", tombstone.id).Scan(&rowid)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM main.memory_fts WHERE rowid = ?", rowid); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx,
			"UPDATE main.memory_entries SET status = 'deleted', body = '', deleted_at = ?, delete_reason = ? "+
				"WHERE rowid = ?", tombstone.deletedAt, tombstone.deleteReason, rowid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func rawTombstones(document map[string]any) []tombstoneRow {
	learnings, _ := document[rawLearningsKey].([]any)
	result := make([]tombstoneRow, 0)
	for _, item := range learnings {
		learning, ok := item.(map[string]any)
		if !ok {
			continue
		}
		status, _ := learning[rawStatusKey].(string)
		deletedAt, _ := learning[rawDeletedAtKey].(string)
		reason, _ := learning[rawDeleteReasonKey].(string)
		if status != deletedStatus && deletedAt == "" && reason == "" {
			continue
		}
		id, _ := learning[rawIDKey].(string)
		if id != "" {
			result = append(result, tombstoneRow{id: id, deletedAt: deletedAt, deleteReason: reason})
		}
	}
	return result
}

func writeRootFile(root *os.Root, rel string, data []byte) error {
	if root == nil {
		return ErrPathRefused
	}
	dir := globalDirPath
	suffix, err := randomSuffix()
	if err != nil {
		return err
	}
	temp := dir + "/" + tempFilePrefix + suffix
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, memoryFileMode)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = root.Remove(temp)
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		_ = root.Remove(temp)
		return err
	}
	if err = file.Close(); err != nil {
		_ = root.Remove(temp)
		return err
	}
	if err = root.Rename(temp, rel); err != nil {
		_ = root.Remove(temp)
		return err
	}
	dirHandle, err := root.Open(dir)
	if err != nil {
		return err
	}
	if err = dirHandle.Sync(); err != nil {
		_ = dirHandle.Close()
		return err
	}
	return dirHandle.Close()
}

func randomSuffix() (string, error) {
	var raw [tempRandomBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
