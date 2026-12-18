package configstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

const (
	runtimeDirectory   = ".exa"
	databaseFile       = "config.db"
	walSuffix          = "-wal"
	sharedMemorySuffix = "-shm"
	rollbackSuffix     = "-journal"

	sqlitePermission   = 3
	sqliteBusy         = 5
	sqliteLocked       = 6
	sqliteReadOnlyCode = 8
	sqliteIOError      = 10
	sqliteCantOpen     = 14
	sqlitePrimary      = 0xff
)

// ErrorKind describes a closed configuration store refusal.
type ErrorKind string

// Configuration store refusal kinds.
const (
	NotFound         ErrorKind = "not_found"
	NotRegular       ErrorKind = "not_regular"
	Symlink          ErrorKind = "symlink"
	OpenFailed       ErrorKind = "open_failed"
	NotConfigStore   ErrorKind = "not_config_store"
	SchemaRefused    ErrorKind = "schema_refused"
	InvalidRow       ErrorKind = "invalid_row"
	ResultTooLarge   ErrorKind = "result_too_large"
	Canceled         ErrorKind = "canceled"
	DeadlineExceeded ErrorKind = "deadline_exceeded"
	Busy             ErrorKind = "busy"
	ActorRefused     ErrorKind = "actor_refused"
	UnknownKey       ErrorKind = "unknown_key"
	InvalidValue     ErrorKind = "invalid_value"
	HeadMoved        ErrorKind = "config_head_moved"
	RateLimited      ErrorKind = "rate_limited"
	HistoryNotFound  ErrorKind = "history_not_found"
	RecoveryRefused  ErrorKind = "recovery_refused"
	KeyLocked        ErrorKind = "key_locked"
	PathBlocked      ErrorKind = "path_blocked"
)

// Error holds the store refusal and an optional diagnostic cause.
type Error struct {
	Kind  ErrorKind
	cause error
}

// Error returns the single path-free store category.
func (e *Error) Error() string { return string(e.Kind) }

// Unwrap retains the underlying error for programmatic classification.
func (e *Error) Unwrap() error { return e.cause }

// KindOf returns the store category, or open_failed for other errors.
func KindOf(err error) ErrorKind {
	if refusal, ok := errors.AsType[*Error](err); ok {
		return refusal.Kind
	}
	return OpenFailed
}

// Store owns the connection admitted for durable override reads.
type Store struct {
	handle *sqlitefile.ReadHandle
}

// OpenRead opens an existing configuration store through a reserved read-only connection.
func OpenRead(ctx context.Context, root string) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, classify(ctx, err, OpenFailed)
	}
	path, err := admittedPath(root)
	if err != nil {
		return nil, classify(ctx, err, OpenFailed)
	}
	handle, err := sqlitefile.OpenReadOnly(ctx, path, sqlitefile.ReadOptions{CheckSchema: admitSchema})
	if err != nil {
		return nil, classify(ctx, err, NotConfigStore)
	}
	return &Store{handle: handle}, nil
}

func admittedPath(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", &Error{Kind: OpenFailed}
	}
	dir, err := filepath.Abs(filepath.Join(root, runtimeDirectory))
	if err != nil {
		return "", err
	}
	if err := sqlitefile.CheckDir(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, databaseFile)
	if err := sqlitefile.CheckPath(path, false); err != nil {
		return "", err
	}
	for _, suffix := range []string{walSuffix, sharedMemorySuffix, rollbackSuffix} {
		if err := sqlitefile.CheckPath(path+suffix, true); err != nil {
			return "", err
		}
	}
	return path, nil
}

func classify(ctx context.Context, err error, fallback ErrorKind) error {
	if kind, cause := contextRefusal(ctx, err); kind != "" {
		return &Error{Kind: kind, cause: cause}
	}
	if _, ok := errors.AsType[*Error](err); ok {
		return err
	}
	if pathErr, ok := errors.AsType[*sqlitefile.Error](err); ok {
		return &Error{Kind: ErrorKind(pathErr.Kind), cause: err}
	}
	if unusableConnection(err) {
		fallback = OpenFailed
	} else if code := sqliteCode(err); code == sqliteBusy || code == sqliteLocked {
		fallback = Busy
	}
	return &Error{Kind: fallback, cause: err}
}

func contextRefusal(ctx context.Context, err error) (kind ErrorKind, cause error) {
	cause = ctx.Err()
	if cause == nil {
		cause = err
	}
	switch {
	case errors.Is(cause, context.Canceled):
		return Canceled, cause
	case errors.Is(cause, context.DeadlineExceeded):
		return DeadlineExceeded, cause
	default:
		return "", nil
	}
}

func sqliteCode(err error) int {
	if driverErr, ok := errors.AsType[*sqlite.Error](err); ok {
		return driverErr.Code() & sqlitePrimary
	}
	return 0
}

func unusableConnection(err error) bool {
	switch sqliteCode(err) {
	case sqliteReadOnlyCode, sqlitePermission, sqliteIOError, sqliteCantOpen:
		return true
	}
	return errors.Is(err, sql.ErrConnDone) || errors.Is(err, driver.ErrBadConn)
}

// Close releases the admitted connection and its pool.
func (s *Store) Close() error {
	if s == nil || s.handle == nil {
		return nil
	}
	if err := s.handle.Close(); err != nil {
		return &Error{Kind: OpenFailed, cause: err}
	}
	return nil
}
