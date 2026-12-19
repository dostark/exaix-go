package configstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// OverrideHardLimit is the largest accepted number of override rows before compact.
	OverrideHardLimit = 1_000_000
	// OverrideWarnThreshold is the row count that logs a warning.
	OverrideWarnThreshold = 100_000
	// CLIDebounceWindowSeconds is the kept CLI debounce window.
	CLIDebounceWindowSeconds = 5
	// CLIDebounceMaxWrites is the kept CLI write count inside one debounce window.
	CLIDebounceMaxWrites = 10

	driverName           = "sqlite"
	runtimeDirMode       = 0o700
	configSourceCLI      = "cli"
	configSourceRollback = "rollback"
	configSwapHot        = "hot"
	configSwapRestart    = "restart"
	configChecksumKey    = "_checksum"
	configDebounceWindow = "-5 seconds"
	sqliteModeParam      = "mode"
	logFieldRows         = "rows"
	configJournalMode    = "wal"
	configBusyRetry      = 10 * time.Millisecond
	boolTrueText         = "true"
	boolFalseText        = "false"
)

// WriteOptions carries the optional write guards of one override write.
type WriteOptions struct {
	// ExpectedHead refuses the write when the key's latest history ID differs.
	ExpectedHead *int64
	// DryRun performs the same validation and writes nothing.
	DryRun bool
}

// WriterLimits overrides the kept store limits. A zero field keeps the kept default.
type WriterLimits struct {
	HardLimit     int64
	WarnThreshold int64
	DebounceMax   int
}

// Writer owns the read-write connection of one configuration store.
type Writer struct {
	db                  *sql.DB
	logger              *slog.Logger
	hardLimit           int64
	warnThreshold       int64
	debounceMax         int
	recoverBeforeCommit func() error
}

type writeGuards struct {
	hardLimit bool
	debounce  bool
	validate  func() error
}

type overrideWrite struct {
	key    string
	text   *string
	source string
	swap   string
}

// OpenWrite opens or creates <root>/.exa/config.db and admits the three configuration tables.
func OpenWrite(ctx context.Context, root string) (*Writer, error) {
	if err := ctx.Err(); err != nil {
		return nil, classify(ctx, err, OpenFailed)
	}
	path, err := admittedWritePath(root)
	if err != nil {
		return nil, classify(ctx, err, OpenFailed)
	}
	db, err := sql.Open(driverName, writeDSN(path))
	if err != nil {
		return nil, classify(ctx, err, OpenFailed)
	}
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, classify(ctx, err, OpenFailed)
	}
	if err = ensureWriteJournalMode(ctx, db); err != nil {
		_ = db.Close()
		return nil, classify(ctx, err, OpenFailed)
	}
	if err = ensureSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, classify(ctx, err, OpenFailed)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, classify(ctx, err, OpenFailed)
	}
	admitErr := admitSchema(ctx, conn)
	_ = conn.Close()
	if admitErr != nil {
		_ = db.Close()
		return nil, classify(ctx, admitErr, SchemaRefused)
	}
	return &Writer{
		db: db, logger: slog.Default(),
		hardLimit: OverrideHardLimit, warnThreshold: OverrideWarnThreshold, debounceMax: CLIDebounceMaxWrites,
	}, nil
}

// SetLogger replaces the writer logger.
func (w *Writer) SetLogger(logger *slog.Logger) {
	if logger != nil {
		w.logger = logger
	}
}

// SetLimits overrides the store limits for tests. A zero field keeps the kept default.
func (w *Writer) SetLimits(limits WriterLimits) {
	if limits.HardLimit > 0 {
		w.hardLimit = limits.HardLimit
	}
	if limits.WarnThreshold > 0 {
		w.warnThreshold = limits.WarnThreshold
	}
	if limits.DebounceMax > 0 {
		w.debounceMax = limits.DebounceMax
	}
}

// Close releases the writer connection pool.
func (w *Writer) Close() error {
	if w == nil || w.db == nil {
		return nil
	}
	if err := w.db.Close(); err != nil {
		return &Error{Kind: OpenFailed, cause: err}
	}
	return nil
}

func admittedWritePath(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", &Error{Kind: OpenFailed}
	}
	dir, err := filepath.Abs(filepath.Join(root, runtimeDirectory))
	if err != nil {
		return "", err
	}
	if err := ensureRuntimeDir(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, databaseFile)
	if err := sqlitefile.CheckPath(path, true); err != nil {
		return "", err
	}
	for _, suffix := range []string{walSuffix, sharedMemorySuffix, rollbackSuffix} {
		if err := sqlitefile.CheckPath(path+suffix, true); err != nil {
			return "", err
		}
	}
	return path, nil
}

func ensureRuntimeDir(dir string) error {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if mkdirErr := os.Mkdir(dir, runtimeDirMode); mkdirErr != nil {
			if errors.Is(mkdirErr, os.ErrExist) {
				return ensureRuntimeDir(dir)
			}
			return &Error{Kind: OpenFailed, cause: mkdirErr}
		}
		return nil
	case err != nil:
		return &Error{Kind: OpenFailed, cause: err}
	case info.Mode()&os.ModeSymlink != 0:
		return &Error{Kind: Symlink}
	case !info.IsDir():
		return &Error{Kind: NotRegular}
	default:
		return nil
	}
}

// ensureWriteJournalMode switches the store to WAL once without failing a concurrent opener.
// SQLite can return busy from the journal mode change before the busy handler waits.
func ensureWriteJournalMode(ctx context.Context, db *sql.DB) error {
	for {
		ready, err := configJournalModeReady(ctx, db)
		if err == nil && ready {
			return nil
		}
		if err != nil {
			if waitErr := waitConfigBusy(ctx, err); waitErr != nil {
				return waitErr
			}
			continue
		}
		if err := waitConfigRetry(ctx); err != nil {
			return err
		}
	}
}

func configJournalModeReady(ctx context.Context, db *sql.DB) (bool, error) {
	mode, err := readJournalMode(ctx, db, "PRAGMA journal_mode")
	if err != nil {
		return false, err
	}
	if strings.EqualFold(mode, configJournalMode) {
		return true, nil
	}
	changed, err := readJournalMode(ctx, db, "PRAGMA journal_mode=WAL")
	if err != nil {
		return false, err
	}
	return strings.EqualFold(changed, configJournalMode), nil
}

func readJournalMode(ctx context.Context, db *sql.DB, query string) (string, error) {
	var mode string
	err := db.QueryRowContext(ctx, query).Scan(&mode)
	return mode, err
}

func waitConfigBusy(ctx context.Context, err error) error {
	code := sqliteCode(err)
	if code != sqliteBusy && code != sqliteLocked {
		return err
	}
	return waitConfigRetry(ctx)
}

func waitConfigRetry(ctx context.Context) error {
	timer := time.NewTimer(configBusyRetry)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func writeDSN(absolute string) string {
	busy := strconv.FormatInt(sqlitefile.BusyTimeoutMs(schemas.DefaultSQLiteBusyTimeoutMs), 10)
	query := url.Values{}
	query.Set(sqliteModeParam, "rwc")
	query.Set("_txlock", "immediate")
	query.Add("_pragma", "busy_timeout("+busy+")")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "synchronous(FULL)")
	query.Add("_pragma", "trusted_schema(0)")
	return sqlitefile.FileURI(absolute, query)
}

func requireOperator(by leaf.ActorType) error {
	if by != leaf.ActorTypeUser {
		return &Error{Kind: ActorRefused}
	}
	return nil
}

// overrideText converts one normalized value to the stored override text. The isNull result reports an explicit null.
func overrideText(value schemas.Value) (text string, isNull bool, err error) {
	switch value.Kind {
	case schemas.KindNull:
		return "", true, nil
	case schemas.KindString:
		return value.Text, false, nil
	case schemas.KindInt, schemas.KindFloat:
		return value.Number, false, nil
	case schemas.KindBool:
		if value.Bool {
			return boolTrueText, false, nil
		}
		return boolFalseText, false, nil
	case schemas.KindList:
		items := make([]string, 0, len(value.Items))
		for _, item := range value.Items {
			converted, null, itemErr := overrideText(item)
			if itemErr != nil || null {
				return "", false, &Error{Kind: InvalidValue}
			}
			items = append(items, converted)
		}
		encoded, err := json.Marshal(items)
		if err != nil {
			return "", false, &Error{Kind: InvalidValue}
		}
		return string(encoded), false, nil
	default:
		return "", false, &Error{Kind: InvalidValue}
	}
}

// Set validates and appends one override row inside one write transaction.
func (w *Writer) Set(
	ctx context.Context, path string, value schemas.Value, by leaf.ActorType, opts WriteOptions,
) (OverrideRow, error) {
	if err := requireOperator(by); err != nil {
		return OverrideRow{}, err
	}
	registry := l1.NewAdminConfigRegistry()
	if _, found := registry.Definition(path); !found {
		return OverrideRow{}, &Error{Kind: UnknownKey}
	}
	text, isNull, err := overrideText(value)
	if err != nil {
		return OverrideRow{}, err
	}
	var stored *string
	if !isNull {
		stored = &text
	}
	validate := func() error {
		if _, resolveErr := registry.Resolve(path, l1.ConfigSources{
			Overrides: []l1.ConfigOverride{{Key: path, Value: stored}},
		}); resolveErr != nil {
			return &Error{Kind: InvalidValue, cause: resolveErr}
		}
		return nil
	}
	return w.write(ctx, path, stored, configSourceCLI, configSwapHot, opts, writeGuards{
		hardLimit: stored != nil, debounce: true, validate: validate,
	})
}

// Unset appends a null override row for a registered key.
func (w *Writer) Unset(
	ctx context.Context, path string, by leaf.ActorType, opts WriteOptions,
) (OverrideRow, error) {
	if err := requireOperator(by); err != nil {
		return OverrideRow{}, err
	}
	if _, found := l1.NewAdminConfigRegistry().Definition(path); !found {
		return OverrideRow{}, &Error{Kind: UnknownKey}
	}
	return w.write(ctx, path, nil, configSourceCLI, configSwapHot, opts, writeGuards{})
}

// Rollback appends a row that restores the value and swap class of one history row of the key.
func (w *Writer) Rollback(
	ctx context.Context, path string, historyID int64, by leaf.ActorType, opts WriteOptions,
) (OverrideRow, error) {
	if err := requireOperator(by); err != nil {
		return OverrideRow{}, err
	}
	if historyID < 1 {
		return OverrideRow{}, &Error{Kind: HistoryNotFound}
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return OverrideRow{}, classify(ctx, err, OpenFailed)
	}
	defer func() { _ = tx.Rollback() }()
	target, err := historyRow(ctx, tx, path, historyID)
	if errors.Is(err, sql.ErrNoRows) {
		return OverrideRow{}, &Error{Kind: HistoryNotFound}
	}
	if err != nil {
		return OverrideRow{}, classify(ctx, err, InvalidRow)
	}
	if validateErr := validateRestoredValue(path, target.Value); validateErr != nil {
		return OverrideRow{}, validateErr
	}
	row, err := w.writeTx(ctx, tx, overrideWrite{
		key: path, text: target.Value, source: configSourceRollback, swap: target.SwapClass,
	}, opts, writeGuards{hardLimit: target.Value != nil})
	if err != nil {
		return OverrideRow{}, err
	}
	if err = tx.Commit(); err != nil {
		return OverrideRow{}, classify(ctx, err, OpenFailed)
	}
	return row, nil
}

func validateRestoredValue(path string, value *string) error {
	if value == nil {
		return nil
	}
	registry := l1.NewAdminConfigRegistry()
	if _, found := registry.Definition(path); !found {
		return nil
	}
	if _, err := registry.Resolve(path, l1.ConfigSources{
		Overrides: []l1.ConfigOverride{{Key: path, Value: value}},
	}); err != nil {
		return &Error{Kind: InvalidValue, cause: err}
	}
	return nil
}

func historyRow(ctx context.Context, tx *sql.Tx, path string, id int64) (OverrideRow, error) {
	var unset bool
	var value, source, swap, created []byte
	if err := tx.QueryRowContext(ctx,
		"SELECT value IS NULL, CAST(value AS BLOB), CAST(source AS BLOB), "+
			"CAST(swap_class AS BLOB), CAST(created_at AS BLOB) "+
			"FROM main.config_overrides WHERE key = ? AND id = ?", path, id,
	).Scan(&unset, &value, &source, &swap, &created); err != nil {
		return OverrideRow{}, err
	}
	for _, field := range [][]byte{value, source, swap, created} {
		if !utf8.Valid(field) {
			return OverrideRow{}, &Error{Kind: InvalidRow}
		}
	}
	row := OverrideRow{Key: path, ID: id, Source: string(source), SwapClass: string(swap), CreatedAt: string(created)}
	if !unset {
		row.Value = new(string(value))
	}
	return row, nil
}

func (w *Writer) write(
	ctx context.Context, key string, text *string, source, swap string, opts WriteOptions, guards writeGuards,
) (OverrideRow, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return OverrideRow{}, classify(ctx, err, OpenFailed)
	}
	defer func() { _ = tx.Rollback() }()
	row, err := w.writeTx(ctx, tx, overrideWrite{key: key, text: text, source: source, swap: swap}, opts, guards)
	if err != nil {
		return OverrideRow{}, err
	}
	if err = tx.Commit(); err != nil {
		return OverrideRow{}, classify(ctx, err, OpenFailed)
	}
	return row, nil
}

func (w *Writer) writeTx(
	ctx context.Context, tx *sql.Tx, write overrideWrite, opts WriteOptions, guards writeGuards,
) (OverrideRow, error) {
	if ruleErr := checkWriteRules(ctx, tx, write.key); ruleErr != nil {
		return OverrideRow{}, ruleErr
	}
	if guards.validate != nil {
		if validateErr := guards.validate(); validateErr != nil {
			return OverrideRow{}, validateErr
		}
	}
	if headErr := checkExpectedHead(ctx, tx, write.key, opts.ExpectedHead); headErr != nil {
		return OverrideRow{}, headErr
	}
	if guards.debounce {
		if debounceErr := w.checkDebounce(ctx, tx); debounceErr != nil {
			return OverrideRow{}, debounceErr
		}
	}
	if hardErr := w.checkHardLimit(ctx, tx, guards.hardLimit); hardErr != nil {
		return OverrideRow{}, hardErr
	}
	planned := OverrideRow{Value: write.text, Source: write.source, SwapClass: write.swap}
	if opts.DryRun {
		return planned, nil
	}
	row, err := insertOverrideRow(ctx, tx, write.key, write.text, write.source, write.swap)
	if err != nil {
		return OverrideRow{}, classify(ctx, err, OpenFailed)
	}
	if err = persistChecksumTx(ctx, tx); err != nil {
		return OverrideRow{}, classify(ctx, err, OpenFailed)
	}
	return row, nil
}

func checkExpectedHead(ctx context.Context, tx *sql.Tx, key string, expected *int64) error {
	if expected == nil {
		return nil
	}
	var head int64
	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(id), 0) FROM main.config_overrides WHERE key = ?", key).Scan(&head); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	if head != *expected {
		return &Error{Kind: HeadMoved}
	}
	return nil
}

func (w *Writer) checkDebounce(ctx context.Context, tx *sql.Tx) error {
	var recent int64
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM main.config_overrides WHERE source = ? AND created_at >= datetime('now', ?)",
		configSourceCLI, configDebounceWindow).Scan(&recent); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	if recent >= int64(w.debounceMax) {
		return &Error{Kind: RateLimited}
	}
	return nil
}

func (w *Writer) checkHardLimit(ctx context.Context, tx *sql.Tx, enforce bool) error {
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM main.config_overrides").Scan(&count); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	if count >= w.warnThreshold && w.logger != nil {
		w.logger.Warn("config.override.threshold", logFieldRows, count, "threshold", w.warnThreshold)
	}
	if enforce && count >= w.hardLimit {
		return &Error{Kind: RateLimited}
	}
	return nil
}

func insertOverrideRow(
	ctx context.Context, tx *sql.Tx, key string, text *string, source, swap string,
) (OverrideRow, error) {
	result, err := tx.ExecContext(ctx,
		"INSERT INTO main.config_overrides (key, value, source, swap_class) VALUES (?, ?, ?, ?)",
		key, nullableArg(text), source, swap)
	if err != nil {
		return OverrideRow{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return OverrideRow{}, err
	}
	var createdAt string
	if err := tx.QueryRowContext(ctx,
		"SELECT CAST(created_at AS TEXT) FROM main.config_overrides WHERE id = ?", id).Scan(&createdAt); err != nil {
		return OverrideRow{}, err
	}
	return OverrideRow{ID: id, Value: text, Source: source, SwapClass: swap, CreatedAt: createdAt}, nil
}

func nullableArg(text *string) any {
	if text == nil {
		return nil
	}
	return *text
}
