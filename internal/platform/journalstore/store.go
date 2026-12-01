package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	// The CGO-free SQLite driver registers itself for this package only.
	"modernc.org/sqlite"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	driverName       = "sqlite"
	activityTable    = "activity"
	journalTableType = "table"
	walSuffix        = "-wal"
	rollbackSuffix   = "-journal"
	uriMode          = "mode" // the SQLite URI parameter that selects the access mode
	// Primary result codes of SQLite, and the mask that strips an extended code.
	sqliteBusyCode   = 5
	sqliteLockedCode = 6
	sqliteReadOnly   = 8
	sqlitePermission = 3
	sqliteIOError    = 10
	sqliteCantOpen   = 14
	sqlitePrimary    = 0xff
	chainQuery       = "SELECT id, trace_id, actor, action_type, CAST(timestamp AS TEXT), payload, " +
		"prev_hash, row_hash FROM activity ORDER BY rowid"
)

// StoreErrorKind is the closed set of store failures. It never holds a host path or row content.
type StoreErrorKind string

// The closed store error kinds.
const (
	StoreNotFound       StoreErrorKind = "not_found"
	StoreNotRegular     StoreErrorKind = "not_regular"
	StoreSymlink        StoreErrorKind = "symlink"
	StoreUnsafeMode     StoreErrorKind = "unsafe_mode"
	StoreOpenFailed     StoreErrorKind = "open_failed"
	StoreNotJournal     StoreErrorKind = "not_journal"
	StoreSchemaRefused  StoreErrorKind = "schema_refused"
	StoreBusy           StoreErrorKind = "busy"
	StoreResultTooLarge StoreErrorKind = "result_too_large"
	StoreWriteFailed    StoreErrorKind = "write_failed"
)

// StoreError reports one store failure by kind only.
type StoreError struct {
	Kind StoreErrorKind
}

// Error returns the kind, never a driver message or a host path.
func (e *StoreError) Error() string { return string(e.Kind) }

// KindOf returns the kind of a store error, or open_failed for any other error.
func KindOf(err error) StoreErrorKind {
	if storeErr, ok := errors.AsType[*StoreError](err); ok {
		return storeErr.Kind
	}
	return StoreOpenFailed
}

func storeError(kind StoreErrorKind) error { return &StoreError{Kind: kind} }

// failure maps a driver or context error to the closed store kinds. A canceled context stays itself.
func failure(ctx context.Context, err error, fallback StoreErrorKind) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return storeError(StoreBusy)
	}
	if driverErr, ok := errors.AsType[*sqlite.Error](err); ok {
		switch driverErr.Code() & sqlitePrimary {
		case sqliteBusyCode, sqliteLockedCode:
			return storeError(StoreBusy)
		}
	}
	return storeError(fallback)
}

// Options configures one store connection set.
type Options struct {
	JournalMode   leaf.SqliteJournalMode
	ForeignKeys   *bool // nil keeps foreign keys on
	BusyTimeoutMs float64
	Create        bool
	Logger        *slog.Logger // receives the store records; nil discards them
}

// The Layer 1 journal contracts that the store and its transaction view satisfy.
var (
	_ l1.JournalReader   = (*Store)(nil)
	_ l1.JournalAppender = (*Store)(nil)
	_ l1.JournalWriter   = (*Store)(nil)
	_ l1.AuditSink       = (*Store)(nil)
	_ l1.JournalTx       = (*writeTx)(nil)
)

// Store owns the SQLite handle of one journal file.
type Store struct {
	db      *sql.DB
	create  bool
	records recorder
}

// Open checks the file and opens the journal with the connection contract.
// It refuses a missing path unless Create is set, a symlink, a non-regular file,
// and the off and memory journal modes. Without Create it also refuses a file that is
// not a journal, before any connection that could write it.
func Open(path string, opts Options) (*Store, error) {
	mode, err := resolveJournalMode(opts.JournalMode)
	if err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, storeError(StoreOpenFailed)
	}
	// Validate the exact path that SQLite opens. filepath.Abs cleans lexical ".."
	// elements, so checking the given path could validate a different file.
	if pathErr := checkPath(absolute, opts.Create); pathErr != nil {
		return nil, pathErr
	}
	ctx := context.Background()
	if !opts.Create {
		if probeErr := probeJournal(ctx, absolute, opts.BusyTimeoutMs); probeErr != nil {
			return nil, probeErr
		}
	}
	db, err := sql.Open(driverName, connectionDSN(absolute, mode, opts))
	if err != nil {
		return nil, storeError(StoreOpenFailed)
	}
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, failure(ctx, err, StoreOpenFailed)
	}
	return &Store{db: db, create: opts.Create, records: newRecorder(opts.Logger)}, nil
}

// Close releases the store handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// ChainRows returns every activity row in rowid order with the timestamp as stored text.
func (s *Store) ChainRows(ctx context.Context) ([]l1.JournalChainRow, error) {
	tableType, err := lookupTableType(ctx, s.db)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, storeError(StoreNotJournal)
	}
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	if tableType != journalTableType {
		return nil, storeError(StoreNotJournal)
	}
	rows, err := s.db.QueryContext(ctx, chainQuery)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	chain := make([]l1.JournalChainRow, 0)
	for rows.Next() {
		var trace, actor, action, payload string
		// A legacy row may hold a NULL id or timestamp. Both read as empty text, as the pinned join does.
		var id, timestamp, prev, rowHash sql.NullString
		if err = rows.Scan(&id, &trace, &actor, &action, &timestamp, &payload, &prev, &rowHash); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		chain = append(chain, l1.JournalChainRow{
			ID: id.String, TraceID: trace, Actor: actor, ActionType: action,
			Timestamp: timestamp.String, Payload: payload,
			PrevHash: nullableText(prev), RowHash: nullableText(rowHash), IDMissing: !id.Valid,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	return chain, nil
}

func nullableText(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}

func resolveJournalMode(mode leaf.SqliteJournalMode) (leaf.SqliteJournalMode, error) {
	switch mode {
	case "":
		return leaf.SqliteJournalWAL, nil
	case leaf.SqliteJournalDelete, leaf.SqliteJournalTruncate, leaf.SqliteJournalPersist, leaf.SqliteJournalWAL:
		return mode, nil
	case leaf.SqliteJournalOff, leaf.SqliteJournalMemory:
		return "", storeError(StoreUnsafeMode)
	default:
		return "", storeError(StoreUnsafeMode)
	}
}

func checkPath(path string, create bool) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !create {
			return storeError(StoreNotFound)
		}
		return nil
	case err != nil:
		return storeError(StoreOpenFailed)
	case info.Mode()&os.ModeSymlink != 0:
		return storeError(StoreSymlink)
	case !info.Mode().IsRegular():
		return storeError(StoreNotRegular)
	default:
		return nil
	}
}

// connectionDSN puts every setting in the DSN, so each pooled connection applies it.
func connectionDSN(absolute string, mode leaf.SqliteJournalMode, opts Options) string {
	busy := strconv.FormatInt(busyTimeoutMs(opts.BusyTimeoutMs), 10)
	fileMode := "rw"
	if opts.Create {
		fileMode = "rwc"
	}
	query := url.Values{}
	query.Set(uriMode, fileMode)
	query.Set("_txlock", "immediate")
	query.Add("_pragma", "busy_timeout("+busy+")")
	query.Add("_pragma", "journal_mode("+string(mode)+")")
	query.Add("_pragma", "foreign_keys("+boolText(opts.ForeignKeys == nil || *opts.ForeignKeys)+")")
	query.Add("_pragma", "synchronous(FULL)")
	query.Add("_pragma", "trusted_schema(0)")
	return fileURI(absolute, query)
}

// fileURI builds a SQLite file URI with an empty authority, so no path segment reads as a host.
func fileURI(absolute string, query url.Values) string {
	slashed := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	location := url.URL{Scheme: "file", Path: slashed, RawQuery: query.Encode()}
	return location.String()
}

// errNeedsRecovery reports a hot rollback journal that a read-only connection cannot roll back.
var errNeedsRecovery = errors.New("the journal needs recovery")

// probeJournal refuses a file that is not a journal before any connection that could convert it.
// Without a write-ahead log or a rollback journal the connection is immutable, so SQLite creates no side
// file. SQLite rolls a hot rollback journal back through a writable connection that sets no journal mode.
func probeJournal(ctx context.Context, absolute string, busyMs float64) error {
	query := url.Values{}
	query.Set(uriMode, "ro")
	if !sideFileExists(absolute+walSuffix) && !sideFileExists(absolute+rollbackSuffix) {
		query.Set("immutable", "1")
	}
	err := checkThrough(ctx, absolute, query, busyMs)
	if !errors.Is(err, errNeedsRecovery) {
		return err
	}
	err = checkThrough(ctx, absolute, url.Values{uriMode: {"rw"}}, busyMs)
	if errors.Is(err, errNeedsRecovery) {
		// The recovery connection cannot write either.
		return storeError(StoreOpenFailed)
	}
	return err
}

// checkThrough checks the journal schema on one short-lived connection.
func checkThrough(ctx context.Context, absolute string, query url.Values, busyMs float64) error {
	query.Add("_pragma", "busy_timeout("+strconv.FormatInt(busyTimeoutMs(busyMs), 10)+")")
	query.Add("_pragma", "trusted_schema(0)")
	db, err := sql.Open(driverName, fileURI(absolute, query))
	if err != nil {
		return storeError(StoreOpenFailed)
	}
	defer func() { _ = db.Close() }()
	var objects int64
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects)
	if unreadable := accessFailure(err); unreadable != nil {
		return unreadable
	}
	return checkSchema(ctx, db)
}

// accessFailure names a failure to reach the file. Any other result is left to the journal check.
func accessFailure(err error) error {
	driverErr, ok := errors.AsType[*sqlite.Error](err)
	if !ok {
		return nil
	}
	switch driverErr.Code() & sqlitePrimary {
	case sqliteReadOnly:
		return errNeedsRecovery
	case sqlitePermission, sqliteIOError, sqliteCantOpen:
		return storeError(StoreOpenFailed)
	default:
		return nil
	}
}

func sideFileExists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func busyTimeoutMs(value float64) int64 {
	switch {
	case !(value > 0):
		return schemas.DefaultSQLiteBusyTimeoutMs
	case value >= schemas.MaxSQLiteBusyTimeoutMs:
		return schemas.MaxSQLiteBusyTimeoutMs
	default:
		return max(int64(math.Round(value)), 1)
	}
}

func boolText(value bool) string {
	if value {
		return "1"
	}
	return "0"
}
