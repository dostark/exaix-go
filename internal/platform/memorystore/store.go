package memorystore

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	driverName = "sqlite"

	defaultMemorySearchLimit = 20
	maxMemorySearchLimit     = 1000

	bm25TitleWeight      = 5.0
	bm25BodyWeight       = 1.0
	bm25TagsWeight       = 3.0
	snippetMaxTokens     = 64
	runDerivedExpiryDays = 90

	tagSeparator       = "\x1f"
	maxMemoryFileBytes = 4 << 20
	maxMemoryDirItems  = 1024
	timestampLayout    = "2006-01-02T15:04:05.000000000Z"
	sqliteModeParam    = "mode"
	planningRunsDir    = "runs"
)

const (
	createEntriesSQL = `CREATE TABLE IF NOT EXISTS memory_entries (
		rowid INTEGER PRIMARY KEY,
		id TEXT NOT NULL UNIQUE,
		kind TEXT NOT NULL,
		portal TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		tags TEXT NOT NULL,
		trust TEXT NOT NULL,
		trace_id TEXT NOT NULL,
		run_id TEXT NOT NULL,
		principal TEXT NOT NULL,
		source TEXT NOT NULL,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		status TEXT NOT NULL,
		deleted_at TEXT NOT NULL,
		delete_reason TEXT NOT NULL
	)`
	createFTSSQL = `CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(
		title, body, tags,
		tokenize = 'porter unicode61 remove_diacritics 2 tokenchars ''_'''
	)`
	enableSecureDeleteSQL = `INSERT INTO memory_fts(memory_fts, rank) VALUES('secure-delete', 1)`
)

// Store owns the derived memory index and the admitted Memory tree root.
type Store struct {
	db      *sql.DB
	root    *os.Root
	runsDir string
	now     func() time.Time
}

// Open admits the Memory tree and opens or creates the derived index database.
func Open(ctx context.Context, memoryRoot, dbPath string) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := openMemoryRoot(memoryRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	absolute, err := admitDBPath(dbPath)
	if err != nil {
		_ = closeRoot(root)
		return nil, err
	}
	db, err := sql.Open(driverName, writeDSN(absolute))
	if err != nil {
		_ = closeRoot(root)
		return nil, err
	}
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		_ = closeRoot(root)
		return nil, err
	}
	if err = ensureSchema(ctx, db); err != nil {
		_ = db.Close()
		_ = closeRoot(root)
		return nil, err
	}
	store := &Store{
		db: db, root: root, runsDir: filepath.Join(filepath.Dir(absolute), planningRunsDir), now: time.Now,
	}
	if err = store.reconcileDeleted(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	return store, nil
}

// Close releases the index database and the Memory tree handle.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	var dbErr error
	if s.db != nil {
		dbErr = s.db.Close()
	}
	return errors.Join(dbErr, closeRoot(s.root))
}

func closeRoot(root *os.Root) error {
	if root == nil {
		return nil
	}
	return root.Close()
}

func writeDSN(absolute string) string {
	busy := strconv.FormatInt(sqlitefile.BusyTimeoutMs(schemas.DefaultSQLiteBusyTimeoutMs), 10)
	query := url.Values{}
	query.Set(sqliteModeParam, "rwc")
	query.Set("_txlock", "immediate")
	query.Add("_pragma", "busy_timeout("+busy+")")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "synchronous(FULL)")
	query.Add("_pragma", "secure_delete(1)")
	query.Add("_pragma", "trusted_schema(0)")
	return sqlitefile.FileURI(absolute, query)
}

func ensureSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range []string{createEntriesSQL, createFTSSQL} {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, enableSecureDeleteSQL); err != nil {
		return err
	}
	return tx.Commit()
}
