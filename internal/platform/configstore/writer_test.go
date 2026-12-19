package configstore

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

var errRecoveryInterrupted = errors.New("recovery interrupted")

const (
	testGuardrailKey = "guardrail.screen_timeout_ms"
	testTextKey      = "system.active_profile"
)

func insertRawRow(t *testing.T, root, key string, value *string) {
	t.Helper()
	insertRawRowWithSwap(t, root, key, value, configSwapHot)
}

func insertRawRowWithSwap(t *testing.T, root, key string, value *string, swap string) {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(),
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (?, ?, 'cli', ?)",
		key, nullableArg(value), swap); err != nil {
		t.Fatal(err)
	}
}

func numberValue(text string) schemas.Value {
	return schemas.Value{Kind: schemas.KindInt, Number: text}
}

func openWriter(t *testing.T, root string) *Writer {
	t.Helper()
	writer, err := OpenWrite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return writer
}

func setNumber(t *testing.T, writer *Writer, number string, opts WriteOptions) (OverrideRow, error) {
	t.Helper()
	return writer.Set(t.Context(), testGuardrailKey, numberValue(number), leaf.ActorTypeUser, opts)
}

func mustSetNumber(t *testing.T, writer *Writer, number string, opts WriteOptions) OverrideRow {
	t.Helper()
	row, err := setNumber(t, writer, number, opts)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func historyRows(t *testing.T, root string) []OverrideRow {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	history, err := store.History(t.Context(), testGuardrailKey, DefaultHistoryLimit)
	if err != nil {
		t.Fatal(err)
	}
	return history
}

func TestSetWritesOverrideAndHistory(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	row := mustSetNumber(t, writer, "2500", WriteOptions{})
	if row.Value == nil || *row.Value != "2500" || row.Source != "cli" || row.SwapClass != "hot" {
		t.Fatalf("row = %+v", row)
	}
	if row.ID != 1 || row.CreatedAt == "" {
		t.Fatalf("row id or created_at = %+v", row)
	}
	history := historyRows(t, root)
	if len(history) != 1 || history[0].Value == nil || *history[0].Value != "2500" {
		t.Fatalf("history = %+v", history)
	}
}

func TestSetRefusesInvalidInputs(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	_, err := writer.Set(t.Context(), testGuardrailKey, numberValue("3000"),
		leaf.ActorTypeMcpClient, WriteOptions{})
	if KindOf(err) != ActorRefused {
		t.Fatalf("mcp client error = %v, want actor_refused", err)
	}
	_, err = writer.Set(t.Context(), "unregistered.key", numberValue("1"), leaf.ActorTypeUser, WriteOptions{})
	if KindOf(err) != UnknownKey {
		t.Fatalf("unknown key error = %v, want unknown_key", err)
	}
	_, err = setNumber(t, writer, "5", WriteOptions{})
	if KindOf(err) != InvalidValue {
		t.Fatalf("out of range error = %v, want invalid_value", err)
	}
}

func TestExpectedHeadMismatchRefused(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	stale := int64(0)
	_, err := setNumber(t, writer, "2600", WriteOptions{ExpectedHead: &stale})
	if KindOf(err) != HeadMoved {
		t.Fatalf("stale expected head error = %v, want config_head_moved", err)
	}
	current := int64(1)
	mustSetNumber(t, writer, "2600", WriteOptions{ExpectedHead: &current})
	_, err = writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser,
		WriteOptions{ExpectedHead: &current})
	if KindOf(err) != HeadMoved {
		t.Fatalf("stale unset error = %v, want config_head_moved", err)
	}
	history := historyRows(t, root)
	if len(history) != 2 || history[0].Value == nil || *history[0].Value != "2600" {
		t.Fatalf("history after refused writes = %+v", history)
	}
}

func TestSetRateLimitAndHardLimit(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	var logs bytes.Buffer
	writer.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	writer.hardLimit = 8
	writer.warnThreshold = 2
	writer.debounceMax = 2
	for index := range 2 {
		if _, err := setNumber(t, writer, "2500", WriteOptions{}); err != nil {
			t.Fatalf("write %d: %v", index, err)
		}
	}
	_, err := setNumber(t, writer, "2500", WriteOptions{})
	if KindOf(err) != RateLimited {
		t.Fatalf("debounce error = %v, want rate_limited", err)
	}
	if !strings.Contains(logs.String(), "config.override.threshold") {
		t.Fatalf("warn threshold log missing: %s", logs.String())
	}
	writer.hardLimit = 5
	writer.warnThreshold = 100
	writer.debounceMax = 100
	mustSetNumber(t, writer, "2500", WriteOptions{})
	_, err = setNumber(t, writer, "2500", WriteOptions{})
	if KindOf(err) != RateLimited {
		t.Fatalf("hard limit error = %v, want rate_limited", err)
	}
	if _, err = writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser, WriteOptions{}); err != nil {
		t.Fatalf("recovery unset at hard limit: %v", err)
	}
}

func TestDryRunLeavesStoreUnchanged(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	dryRun := WriteOptions{DryRun: true}
	row, err := setNumber(t, writer, "2500", dryRun)
	if err != nil || row.Value == nil || *row.Value != "2500" {
		t.Fatalf("dry run row = %+v, %v", row, err)
	}
	_, err = setNumber(t, writer, "5", dryRun)
	if KindOf(err) != InvalidValue {
		t.Fatalf("invalid dry run error = %v, want invalid_value", err)
	}
	stale := int64(9)
	dryRunStale := WriteOptions{DryRun: true, ExpectedHead: &stale}
	_, err = setNumber(t, writer, "2500", dryRunStale)
	if KindOf(err) != HeadMoved {
		t.Fatalf("dry run expected head error = %v, want config_head_moved", err)
	}
	if _, err = writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser, dryRun); err != nil {
		t.Fatalf("dry run unset: %v", err)
	}
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.Overrides(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("dry run wrote rows: %+v", rows)
	}
}

func TestOverridesListsLatestPerKey(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	_, err := writer.Set(t.Context(), testTextKey, schemas.Value{Kind: schemas.KindString, Text: "dev"},
		leaf.ActorTypeUser, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mustSetNumber(t, writer, "3000", WriteOptions{})
	if _, err = writer.Unset(t.Context(), testTextKey, leaf.ActorTypeUser, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	checksum := "abc"
	insertRawRow(t, root, configChecksumKey, &checksum)
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.Overrides(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("overrides = %+v, want two rows", rows)
	}
	if rows[0].Key != testGuardrailKey || rows[0].Value == nil || *rows[0].Value != "3000" {
		t.Fatalf("first override = %+v", rows[0])
	}
	if rows[1].Key != testTextKey || rows[1].Value != nil {
		t.Fatalf("second override = %+v", rows[1])
	}
}

func stringValue(text string) schemas.Value {
	return schemas.Value{Kind: schemas.KindString, Text: text}
}

func insertInvalidValueRow(t *testing.T, root, key string) {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(),
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (?, CAST(X'80FF' AS TEXT), 'cli', 'hot')",
		key); err != nil {
		t.Fatal(err)
	}
}

func rawOverrideIDs(t *testing.T, root string) []int64 {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), "SELECT id FROM config_overrides ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func readEffectiveOverrides(t *testing.T, root string) []OverrideRow {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.Overrides(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func verifyIntegrity(t *testing.T, root string) IntegrityResult {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	result, err := store.VerifyIntegrity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRollbackAddsHistoryRow(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	mustSetNumber(t, writer, "3000", WriteOptions{})
	row, err := writer.Rollback(t.Context(), testGuardrailKey, 1, leaf.ActorTypeUser, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if row.ID != 5 || row.Value == nil || *row.Value != "2500" ||
		row.Source != "rollback" || row.SwapClass != "hot" {
		t.Fatalf("rollback row = %+v", row)
	}
	history := historyRows(t, root)
	if len(history) != 3 || history[0].ID != 5 || history[1].ID != 3 || history[2].ID != 1 {
		t.Fatalf("history ids = %+v", history)
	}
	if history[0].Source != "rollback" || history[0].SwapClass != "hot" {
		t.Fatalf("rollback history row = %+v", history[0])
	}
}

func TestRollbackRejectsForeignID(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	profile, err := writer.Set(t.Context(), testTextKey, stringValue("dev"), leaf.ActorTypeUser, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = writer.Rollback(t.Context(), testGuardrailKey, profile.ID, leaf.ActorTypeUser, WriteOptions{})
	if KindOf(err) != HistoryNotFound {
		t.Fatalf("foreign rollback error = %v, want history_not_found", err)
	}
	_, err = writer.Rollback(t.Context(), testGuardrailKey, 999, leaf.ActorTypeUser, WriteOptions{})
	if KindOf(err) != HistoryNotFound {
		t.Fatalf("missing rollback error = %v, want history_not_found", err)
	}
	history := historyRows(t, root)
	if len(history) != 1 || history[0].Value == nil || *history[0].Value != "2500" {
		t.Fatalf("history after refused rollback = %+v", history)
	}
}

func TestCompactRecoversCorruptOverrides(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	mustSetNumber(t, writer, "3000", WriteOptions{})
	insertInvalidValueRow(t, root, testGuardrailKey)
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Overrides(t.Context()); KindOf(err) != InvalidRow {
		_ = store.Close()
		t.Fatalf("corrupt read error = %v, want invalid_row", err)
	}
	_ = store.Close()
	removed, err := writer.CompactRecover(t.Context(), leaf.ActorTypeUser)
	if err != nil || removed != 1 {
		t.Fatalf("recover = %d, %v, want 1 removed", removed, err)
	}
	rows := readEffectiveOverrides(t, root)
	if len(rows) != 1 || rows[0].Value == nil || *rows[0].Value != "3000" {
		t.Fatalf("recovered overrides = %+v", rows)
	}
	if result := verifyIntegrity(t, root); !result.OK {
		t.Fatalf("integrity after recovery = %+v", result)
	}
	badRoot := t.TempDir()
	exaDir := filepath.Join(badRoot, runtimeDirectory)
	if err = os.Mkdir(exaDir, runtimeDirMode); err != nil {
		t.Fatal(err)
	}
	badPath := filepath.Join(exaDir, databaseFile)
	original := []byte("not a sqlite database")
	if err = os.WriteFile(badPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = RecoverConfig(t.Context(), badRoot, leaf.ActorTypeUser); KindOf(err) != RecoveryRefused {
		t.Fatalf("unreadable recovery error = %v, want recovery_refused", err)
	}
	after, err := os.ReadFile(badPath)
	if err != nil || !bytes.Equal(after, original) {
		t.Fatalf("unreadable source changed: %v", err)
	}
}

func assertSingleHistoryRow(t *testing.T, root string, wantID int64, wantValue string) {
	t.Helper()
	history := historyRows(t, root)
	if len(history) != 1 || history[0].ID != wantID || history[0].Value == nil || *history[0].Value != wantValue {
		t.Fatalf("history = %+v, want id %d value %q", history, wantID, wantValue)
	}
}

func assertRecoveredOverrides(t *testing.T, root string) {
	t.Helper()
	rows := readEffectiveOverrides(t, root)
	if len(rows) != 2 || rows[0].Key != testGuardrailKey || rows[0].Value == nil || *rows[0].Value != "3000" {
		t.Fatalf("recovered overrides = %+v", rows)
	}
	if rows[1].Key != testTextKey || rows[1].Value == nil || *rows[1].Value != "dev" {
		t.Fatalf("recovered profile = %+v", rows[1])
	}
	if result := verifyIntegrity(t, root); !result.OK {
		t.Fatalf("integrity after recovery = %+v", result)
	}
}

func TestConfigCompactRecoveryIsAtomic(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	mustSetNumber(t, writer, "3000", WriteOptions{})
	if _, err := writer.Set(t.Context(), testTextKey, stringValue("dev"),
		leaf.ActorTypeUser, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	removed, err := writer.Compact(t.Context(), leaf.ActorTypeUser)
	if err != nil || removed != 3 {
		t.Fatalf("compact = %d, %v, want 3 removed", removed, err)
	}
	assertSingleHistoryRow(t, root, 3, "3000")
	insertInvalidValueRow(t, root, testGuardrailKey)
	before := rawOverrideIDs(t, root)
	writer.recoverBeforeCommit = func() error { return errRecoveryInterrupted }
	_, err = writer.CompactRecover(t.Context(), leaf.ActorTypeUser)
	if !errors.Is(err, errRecoveryInterrupted) {
		t.Fatalf("interrupted recover error = %v", err)
	}
	if after := rawOverrideIDs(t, root); !reflect.DeepEqual(after, before) {
		t.Fatalf("interrupted recovery changed ids: %v -> %v", before, after)
	}
	writer.recoverBeforeCommit = nil
	if _, err = writer.CompactRecover(t.Context(), leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	assertRecoveredOverrides(t, root)
}

func TestIntegrityChecksumAfterWrite(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	if _, err := writer.Unset(t.Context(), testTextKey, leaf.ActorTypeUser, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(testGuardrailKey + "||2500"))
	want := hex.EncodeToString(digest[:])
	result := verifyIntegrity(t, root)
	if !result.OK || result.Stored == nil || *result.Stored != want || result.Computed != want {
		t.Fatalf("integrity after write = %+v, want %q", result, want)
	}
	value := "9999"
	insertRawRow(t, root, testGuardrailKey, &value)
	tampered := verifyIntegrity(t, root)
	if tampered.OK || tampered.Stored == nil || *tampered.Stored != want || tampered.Computed == want {
		t.Fatalf("tampered integrity = %+v", tampered)
	}
}

func TestConfigHistoryLimit(t *testing.T) {
	if DefaultHistoryLimit != 50 || MaxHistoryLimit != 1000 {
		t.Fatalf("history limits = %d, %d", DefaultHistoryLimit, MaxHistoryLimit)
	}
	root := t.TempDir()
	writer := openWriter(t, root)
	for index := 1; index <= 60; index++ {
		if _, err := writer.db.ExecContext(t.Context(),
			"INSERT INTO main.config_overrides (key, value, source, swap_class) VALUES (?, ?, 'cli', 'hot')",
			testGuardrailKey, strconv.Itoa(index)); err != nil {
			t.Fatal(err)
		}
	}
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.History(t.Context(), testGuardrailKey, DefaultHistoryLimit)
	if err != nil || len(rows) != 50 || rows[0].Value == nil || *rows[0].Value != "60" {
		t.Fatalf("default history = %d, %v", len(rows), err)
	}
	all, err := store.History(t.Context(), testGuardrailKey, MaxHistoryLimit)
	if err != nil || len(all) != 60 {
		t.Fatalf("max history = %d, %v", len(all), err)
	}
	if _, err = store.History(t.Context(), testGuardrailKey, 0); err == nil {
		t.Fatal("zero history limit accepted")
	}
	if _, err = store.History(t.Context(), testGuardrailKey, MaxHistoryLimit+1); err == nil {
		t.Fatal("over-max history limit accepted")
	}
}

func readLocks(t *testing.T, root string) []LockedKey {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	locks, err := store.Locks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return locks
}

func readBlocks(t *testing.T, root string) []BlockRule {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	blocks, err := store.Blocks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return blocks
}

func TestLockedPathRefusesWrites(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	if err := writer.Lock(t.Context(), testGuardrailKey, "managed", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	if _, err := setNumber(t, writer, "3000", WriteOptions{}); KindOf(err) != KeyLocked {
		t.Fatalf("locked set error = %v, want key_locked", err)
	}
	if _, err := writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser,
		WriteOptions{}); KindOf(err) != KeyLocked {
		t.Fatalf("locked unset error = %v, want key_locked", err)
	}
	_, err := writer.Rollback(t.Context(), testGuardrailKey, 1, leaf.ActorTypeUser, WriteOptions{})
	if KindOf(err) != KeyLocked {
		t.Fatalf("locked rollback error = %v, want key_locked", err)
	}
	assertSingleHistoryRow(t, root, 1, "2500")
	if err := writer.Unlock(t.Context(), testGuardrailKey, leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	mustSetNumber(t, writer, "3000", WriteOptions{})
}

func TestBlockPatternMatchesKeptGlob(t *testing.T) {
	tests := []struct {
		pattern string
		key     string
		want    bool
	}{
		{"ai.provider", "ai.provider", true},
		{"ai.provider", "ai.provider.extra", false},
		{"ai.*", "ai.provider", true},
		{"ai.*", "ai", false},
		{"ai.*", "xai.provider", false},
		{"*.model", "ai.model", true},
		{"*.model", "model", false},
		{"*.model", "ai.model.extra", false},
		{"ai.*.model", "ai.x.model", true},
	}
	for _, test := range tests {
		if got := globMatches(test.pattern, test.key); got != test.want {
			t.Errorf("globMatches(%q, %q) = %v, want %v", test.pattern, test.key, got, test.want)
		}
	}
}

func TestBlockedPatternRefusesOperatorWrite(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	mustSetNumber(t, writer, "2500", WriteOptions{})
	if err := writer.Block(t.Context(), "guardrail.*", "fixed", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	if _, err := setNumber(t, writer, "3000", WriteOptions{}); KindOf(err) != PathBlocked {
		t.Fatalf("blocked set error = %v, want path_blocked", err)
	}
	if _, err := writer.Unset(t.Context(), testGuardrailKey, leaf.ActorTypeUser,
		WriteOptions{}); KindOf(err) != PathBlocked {
		t.Fatalf("blocked unset error = %v, want path_blocked", err)
	}
	_, err := writer.Rollback(t.Context(), testGuardrailKey, 1, leaf.ActorTypeUser, WriteOptions{})
	if KindOf(err) != PathBlocked {
		t.Fatalf("blocked rollback error = %v, want path_blocked", err)
	}
	assertSingleHistoryRow(t, root, 1, "2500")
	if err := writer.Unblock(t.Context(), "guardrail.*", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	mustSetNumber(t, writer, "3000", WriteOptions{})
}

func assertSingleBlock(t *testing.T, root string) {
	t.Helper()
	blocks := readBlocks(t, root)
	if len(blocks) != 1 || blocks[0].Pattern != "ai.*" || blocks[0].Reason == nil ||
		*blocks[0].Reason != "first" {
		t.Fatalf("blocks = %+v, want one first rule", blocks)
	}
}

func assertSingleLock(t *testing.T, root string) {
	t.Helper()
	locks := readLocks(t, root)
	if len(locks) != 1 || locks[0].Key != "ai.provider" || locks[0].LockedBy != "cli" ||
		locks[0].Reason == nil || *locks[0].Reason != "other" {
		t.Fatalf("locks = %+v", locks)
	}
}

func TestBlockListUniquePattern(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	if err := writer.Block(t.Context(), "ai.*", "first", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	if err := writer.Block(t.Context(), "ai.*", "second", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	assertSingleBlock(t, root)
	if err := writer.Unblock(t.Context(), "ai.*", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	if blocks := readBlocks(t, root); len(blocks) != 0 {
		t.Fatalf("blocks after unblock = %+v", blocks)
	}
	if err := writer.Lock(t.Context(), "ai.provider", "managed", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	if err := writer.Lock(t.Context(), "ai.provider", "other", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	assertSingleLock(t, root)
	if err := writer.Unlock(t.Context(), "ai.provider", leaf.ActorTypeUser); err != nil {
		t.Fatal(err)
	}
	if locks := readLocks(t, root); len(locks) != 0 {
		t.Fatalf("locks after unlock = %+v", locks)
	}
}

func checksumHistoryRows(t *testing.T, root string, limit int) []OverrideRow {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.History(t.Context(), configChecksumKey, limit)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestVerifyIntegritySeedsMissingChecksum(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	value := "2500"
	insertRawRow(t, root, testGuardrailKey, &value)
	digest := sha256.Sum256([]byte(testGuardrailKey + "||" + value))
	want := hex.EncodeToString(digest[:])
	assertSeededIntegrity(t, writer, want)
	assertChecksumHistory(t, root, want)
	assertSecondIntegrity(t, writer, root, want)
	tamperedValue := "3000"
	insertRawRow(t, root, testGuardrailKey, &tamperedValue)
	assertTamperedIntegrity(t, writer, want)
}

func assertSeededIntegrity(t *testing.T, writer *Writer, want string) {
	t.Helper()
	result, err := writer.VerifyIntegrity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Stored == nil || *result.Stored != want || result.Computed != want {
		t.Fatalf("seeded integrity = %+v, want %q", result, want)
	}
}

func assertChecksumHistory(t *testing.T, root, want string) {
	t.Helper()
	rows := checksumHistoryRows(t, root, 10)
	if len(rows) != 1 || rows[0].Source != configSourceIntegrity || rows[0].SwapClass != configSwapHot ||
		rows[0].Value == nil || *rows[0].Value != want {
		t.Fatalf("checksum rows = %+v, want one seeded row", rows)
	}
}

func assertSecondIntegrity(t *testing.T, writer *Writer, root, want string) {
	t.Helper()
	again, err := writer.VerifyIntegrity(t.Context())
	if err != nil || !again.OK || again.Stored == nil || *again.Stored != want {
		t.Fatalf("second integrity = %+v, %v", again, err)
	}
	if rows := checksumHistoryRows(t, root, 10); len(rows) != 1 {
		t.Fatalf("second verification added checksum rows: %+v", rows)
	}
}

func assertTamperedIntegrity(t *testing.T, writer *Writer, want string) {
	t.Helper()
	mismatch, err := writer.VerifyIntegrity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if mismatch.OK || mismatch.Stored == nil || *mismatch.Stored != want || mismatch.Computed == want {
		t.Fatalf("tampered integrity = %+v, want mismatch against %q", mismatch, want)
	}
}

func TestVerifyIntegrityRefusesMissingChecksumOnRead(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	value := "2500"
	insertRawRow(t, root, testGuardrailKey, &value)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(testGuardrailKey + "||" + value))
	want := hex.EncodeToString(digest[:])
	result := verifyIntegrity(t, root)
	if result.OK || result.Stored != nil || result.Computed != want {
		t.Fatalf("read integrity = %+v, want missing baseline with computed %q", result, want)
	}
	if rows := checksumHistoryRows(t, root, 10); len(rows) != 0 {
		t.Fatalf("read verification wrote checksum rows: %+v", rows)
	}
}

func TestSetWritesKeptHotSwapClass(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	row := mustSetNumber(t, writer, "2500", WriteOptions{})
	if row.Source != configSourceCLI || row.SwapClass != configSwapHot {
		t.Fatalf("set row = %+v, want source cli and swap hot", row)
	}
	history := historyRows(t, root)
	if len(history) != 1 || history[0].SwapClass != configSwapHot {
		t.Fatalf("history = %+v, want hot swap class", history)
	}
}

func TestRollbackPreservesLegacyRestartSwapClass(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	value := "2500"
	insertRawRowWithSwap(t, root, testGuardrailKey, &value, configSwapRestart)
	row, err := writer.Rollback(t.Context(), testGuardrailKey, 1, leaf.ActorTypeUser, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if row.Source != configSourceRollback || row.SwapClass != configSwapRestart {
		t.Fatalf("rollback row = %+v, want restart swap class", row)
	}
	history := historyRows(t, root)
	if len(history) != 2 || history[0].SwapClass != configSwapRestart {
		t.Fatalf("history = %+v, want preserved restart swap class", history)
	}
}

func TestSetArrayOverridePreservesCommaItem(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	const key = "dogfood.context.trusted_agent_roles"
	value := schemas.Value{Kind: schemas.KindList, Items: []schemas.Value{
		{Kind: schemas.KindString, Text: "alpha,beta"},
		{Kind: schemas.KindString, Text: "gamma"},
	}}
	row, err := writer.Set(t.Context(), key, value, leaf.ActorTypeUser, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if row.Value == nil || *row.Value != `["alpha,beta","gamma"]` {
		t.Fatalf("stored array value = %v, want JSON array text", row.Value)
	}
	rows := readEffectiveOverrides(t, root)
	if len(rows) != 1 || rows[0].Value == nil || *rows[0].Value != `["alpha,beta","gamma"]` {
		t.Fatalf("effective array row = %+v", rows)
	}
	resolved, err := l1.NewAdminConfigRegistry().Resolve(key, l1.ConfigSources{
		Overrides: []l1.ConfigOverride{{Key: key, Value: row.Value}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Items) != 2 || resolved.Items[0] != "alpha,beta" || resolved.Items[1] != "gamma" {
		t.Fatalf("resolved array items = %+v", resolved.Items)
	}
}

func TestWriterLimitsUsePackageFields(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	var logs bytes.Buffer
	writer.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	writer.hardLimit = 4
	writer.warnThreshold = 1
	writer.debounceMax = 100
	mustSetNumber(t, writer, "2500", WriteOptions{})
	mustSetNumber(t, writer, "3000", WriteOptions{})
	_, err := setNumber(t, writer, "3500", WriteOptions{})
	if KindOf(err) != RateLimited {
		t.Fatalf("hard limit error = %v, want rate_limited", err)
	}
	if !strings.Contains(logs.String(), "config.override.threshold") {
		t.Fatalf("warn threshold log missing: %s", logs.String())
	}
}

func insertRawKeyRow(t *testing.T, root string, key any, value string) {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(),
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (?, ?, 'cli', 'hot')",
		key, value); err != nil {
		t.Fatal(err)
	}
}

func TestOverridesRejectsOversizedKey(t *testing.T) {
	root := t.TempDir()
	writer := openWriter(t, root)
	insertRawKeyRow(t, root, strings.Repeat("k", MaxConfigResultBytes), "1")
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	_, err = store.Overrides(t.Context())
	if KindOf(err) != ResultTooLarge {
		t.Fatalf("oversized key error = %v, want result_too_large", err)
	}
	_ = writer.Close()
}

func TestOverridesRejectsInvalidKey(t *testing.T) {
	cases := []struct {
		name   string
		insert func(*testing.T, string)
	}{
		{name: "non-text", insert: insertBlobKeyRow},
		{name: "invalid utf8", insert: insertInvalidUTF8KeyRow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertOverridesInvalidKey(t, tc.insert)
		})
	}
}

func insertBlobKeyRow(t *testing.T, root string) {
	t.Helper()
	insertRawKeyRow(t, root, []byte("blob-key"), "1")
}

func insertInvalidUTF8KeyRow(t *testing.T, root string) {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(),
		"INSERT INTO config_overrides (key, value, source, swap_class) "+
			"VALUES (CAST(X'80FF' AS TEXT), '1', 'cli', 'hot')"); err != nil {
		t.Fatal(err)
	}
}

func assertOverridesInvalidKey(t *testing.T, insert func(*testing.T, string)) {
	t.Helper()
	root := t.TempDir()
	writer := openWriter(t, root)
	insert(t, root)
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	_, err = store.Overrides(t.Context())
	if KindOf(err) != InvalidRow {
		t.Fatalf("invalid key error = %v, want invalid_row", err)
	}
	_ = writer.Close()
}

func TestVerifyIntegrityRejectsMalformedRows(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*testing.T, string)
	}{
		{"blob checksum", setupBlobChecksum},
		{"blob checksum key", setupBlobChecksumKey},
		{"blob override key", setupBlobOverrideKey},
		{"blob override value", setupBlobOverrideValue},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			root := t.TempDir()
			writer := openWriter(t, root)
			value := "2500"
			insertRawRow(t, root, testGuardrailKey, &value)
			item.setup(t, root)
			_, err := writer.VerifyIntegrity(t.Context())
			if KindOf(err) != InvalidRow {
				t.Fatalf("verify error = %v, kind = %s, want %s", err, KindOf(err), InvalidRow)
			}
		})
	}
}

func setupBlobChecksum(t *testing.T, root string) {
	t.Helper()
	digest := sha256.Sum256([]byte(testGuardrailKey + "||2500"))
	checksum := hex.EncodeToString(digest[:])
	execRawConfig(t, root,
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (?, CAST(? AS BLOB), ?, ?)",
		configChecksumKey, checksum, configSourceIntegrity, configSwapHot)
}

func setupBlobChecksumKey(t *testing.T, root string) {
	t.Helper()
	execRawConfig(t, root,
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (CAST(? AS BLOB), ?, ?, ?)",
		configChecksumKey, "abc", configSourceIntegrity, configSwapHot)
}

func setupBlobOverrideKey(t *testing.T, root string) {
	t.Helper()
	execRawConfig(t, root,
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (CAST(? AS BLOB), ?, ?, ?)",
		"ai.provider", "openai", configSourceCLI, configSwapHot)
}

func setupBlobOverrideValue(t *testing.T, root string) {
	t.Helper()
	execRawConfig(t, root,
		"INSERT INTO config_overrides (key, value, source, swap_class) VALUES (?, CAST(? AS BLOB), ?, ?)",
		testTextKey, "dev", configSourceCLI, configSwapHot)
}

func execRawConfig(t *testing.T, root, query string, args ...any) {
	t.Helper()
	db, err := sql.Open(driverName, filepath.Join(root, runtimeDirectory, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
