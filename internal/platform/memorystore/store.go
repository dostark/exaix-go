package memorystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	snippetMaxBytes      = 1024
	snippetEllipsis      = "..."
	runDerivedExpiryDays = 90

	tagSeparator       = "\x1f"
	maxMemoryFileBytes = 4 << 20
	maxMemoryDirItems  = 1024
	timestampLayout    = "2006-01-02T15:04:05.000000000Z"
	sqliteModeParam    = "mode"
	planningRunsDir    = "runs"
)

const (
	memorySchemaVersion = 2
	entriesTableBody    = `memory_entries (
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
		delete_reason TEXT NOT NULL,
		code_hash TEXT NOT NULL,
		supersedes TEXT NOT NULL
	)`
	ftsTableBody = `memory_fts USING fts5(
		title, body, tags,
		tokenize = 'porter unicode61 remove_diacritics 2 tokenchars ''_'''
	)`
	createEntriesSQL      = `CREATE TABLE IF NOT EXISTS ` + entriesTableBody
	createFTSSQL          = `CREATE VIRTUAL TABLE IF NOT EXISTS ` + ftsTableBody
	enableSecureDeleteSQL = `INSERT INTO memory_fts(memory_fts, rank) VALUES('secure-delete', 1)`
)

// ErrStoreUnavailable reports an operation attempted when the store database handle is unavailable.
var ErrStoreUnavailable = errors.New("memory store database unavailable")

// Store owns the derived memory index and the admitted Memory tree root.
type Store struct {
	db      *sql.DB
	root    *os.Root
	dbPath  string
	runsDir string
	now     func() time.Time
	logger  *slog.Logger
}

func (s *Store) requireDB() error {
	if s == nil || s.db == nil {
		return ErrStoreUnavailable
	}
	return nil
}

// SetLogger configures the structured logger used by memorystore operations.
func (s *Store) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	s.logger = logger
}

// Open admits the Memory tree and opens or creates the derived index database.
func Open(ctx context.Context, memoryRoot, dbPath string) (*Store, error) {
	return OpenWithRuns(ctx, memoryRoot, dbPath, "")
}

// OpenWithRuns admits the Memory tree and uses runsDir as the planning run directory.
func OpenWithRuns(ctx context.Context, memoryRoot, dbPath, runsDir string) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := openMemoryRoot(memoryRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	absolute, db, err := openAndPrepareDB(ctx, dbPath)
	if err != nil {
		_ = closeRoot(root)
		return nil, err
	}
	if strings.TrimSpace(runsDir) == "" {
		runsDir = filepath.Join(filepath.Dir(absolute), planningRunsDir)
	}
	store := &Store{
		db:      db,
		root:    root,
		dbPath:  absolute,
		runsDir: runsDir,
		now:     time.Now,
		logger:  slog.New(slog.DiscardHandler),
	}
	if err = store.reconcileDeleted(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	return store, nil
}

func openAndPrepareDB(ctx context.Context, dbPath string) (string, *sql.DB, error) {
	absolute, err := admitDBPath(dbPath)
	if err != nil {
		return "", nil, err
	}
	db, err := openSQLitePrepared(ctx, absolute)
	if err == nil {
		return absolute, db, nil
	}
	if !isCorruptDBError(err) {
		return "", nil, err
	}
	if wipeErr := wipeCorruptDB(dbPath); wipeErr != nil {
		return "", nil, wipeErr
	}
	db, err = openSQLitePrepared(ctx, absolute)
	if err != nil {
		return "", nil, err
	}
	return absolute, db, nil
}

func openSQLitePrepared(ctx context.Context, absolute string) (*sql.DB, error) {
	db, err := sql.Open(driverName, writeDSN(absolute))
	if err != nil {
		return nil, err
	}
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = prepareSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func isCorruptDBError(err error) bool {
	if err == nil || errors.Is(err, ErrSchemaRefused) || errors.Is(err, ErrPathRefused) {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not a database") ||
		strings.Contains(msg, "disk image is malformed") ||
		strings.Contains(msg, "sqlite_corrupt") ||
		strings.Contains(msg, "sqlite_notadb")
}

func wipeCorruptDB(dbPath string) error {
	absolute, err := admitDBPath(dbPath)
	if err != nil {
		return err
	}
	dirRoot, err := os.OpenRoot(filepath.Dir(absolute))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPathRefused, err)
	}
	defer func() { _ = dirRoot.Close() }()
	base := filepath.Base(absolute)
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		name := base + suffix
		info, statErr := dirRoot.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: non-regular db file %q", ErrPathRefused, name)
		}
		if rmErr := dirRoot.Remove(name); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return rmErr
		}
	}
	return nil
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

func prepareSchema(ctx context.Context, db *sql.DB) error {
	present, err := schemaPresent(ctx, db)
	if err != nil {
		return err
	}
	if present {
		var version int
		if versionErr := db.QueryRowContext(ctx, "PRAGMA main.user_version").Scan(&version); versionErr != nil {
			return versionErr
		}
		if version != 0 && version != memorySchemaVersion {
			if rebuildErr := rebuildSchema(ctx, db); rebuildErr != nil {
				return rebuildErr
			}
			present = false
		}
	}
	if !present {
		if schemaErr := ensureSchema(ctx, db); schemaErr != nil {
			return schemaErr
		}
	}
	if admitErr := admitSchema(ctx, db); admitErr != nil {
		return admitErr
	}
	_, err = db.ExecContext(ctx, enableSecureDeleteSQL)
	return err
}

func rebuildSchema(ctx context.Context, db *sql.DB) error {
	if err := refuseMemoryTriggers(ctx, db); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{`DROP TABLE IF EXISTS memory_fts`, `DROP TABLE IF EXISTS memory_entries`} {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func schemaPresent(ctx context.Context, db *sql.DB) (bool, error) {
	var count int
	err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM main.sqlite_schema WHERE type = 'table' "+
			"AND name IN ('memory_entries', 'memory_fts')").Scan(&count)
	return count > 0, err
}

func ensureSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range []string{
		createEntriesSQL, createFTSSQL, fmt.Sprintf("PRAGMA main.user_version = %d", memorySchemaVersion),
	} {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func admitSchema(ctx context.Context, db *sql.DB) error {
	var encoding string
	if err := db.QueryRowContext(ctx, "PRAGMA main.encoding").Scan(&encoding); err != nil {
		return err
	}
	if encoding != "UTF-8" {
		return fmt.Errorf("%w: encoding", ErrSchemaRefused)
	}
	for _, table := range []struct {
		name    string
		virtual bool
		columns []string
	}{
		{
			name: "memory_entries",
			columns: []string{
				"rowid", "id", "kind", "portal", "title", "body", "tags", "trust",
				"trace_id", "run_id", "principal", "source", "created_at", "expires_at",
				"status", "deleted_at", "delete_reason", "code_hash", "supersedes",
			},
		},
		{name: "memory_fts", virtual: true, columns: []string{"title", "body", "tags"}},
	} {
		if err := admitMemoryTable(ctx, db, table.name, table.virtual, table.columns); err != nil {
			return err
		}
	}
	if err := refuseMemoryTriggers(ctx, db); err != nil {
		return err
	}
	return admitMemoryIndexes(ctx, db)
}

func admitMemoryTable(ctx context.Context, db *sql.DB, name string, virtual bool, expectedCols []string) error {
	const query = `SELECT type, sql FROM main.sqlite_schema
		WHERE name = ? COLLATE NOCASE AND type IN ('table', 'view')`
	var kind string
	var definition sql.NullString
	err := db.QueryRowContext(ctx, query, name).Scan(&kind, &definition)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: missing %s", ErrSchemaRefused, name)
	}
	if err != nil {
		return err
	}
	if kind != "table" || !definition.Valid {
		return fmt.Errorf("%w: %s", ErrSchemaRefused, name)
	}
	isVirtual := strings.HasPrefix(strings.ToUpper(strings.TrimSpace(definition.String)), "CREATE VIRTUAL TABLE")
	if isVirtual != virtual {
		return fmt.Errorf("%w: %s", ErrSchemaRefused, name)
	}
	cols, err := sqlitefile.TableColumnNames(ctx, db, name)
	if err != nil {
		return err
	}
	if !slices.Equal(cols, expectedCols) {
		return fmt.Errorf("%w: %s", ErrSchemaRefused, name)
	}
	return nil
}

func refuseMemoryTriggers(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx,
		`SELECT name FROM main.sqlite_schema WHERE type = 'trigger' AND (
			tbl_name = 'memory_entries' COLLATE NOCASE OR
			tbl_name = 'memory_fts' COLLATE NOCASE OR
			tbl_name LIKE 'memory_fts_%'
		)`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return fmt.Errorf("%w: trigger", ErrSchemaRefused)
	}
	return rows.Err()
}

func admitMemoryIndexes(ctx context.Context, db *sql.DB) error {
	tables := []struct {
		name    string
		allowed []string
	}{
		{name: "memory_entries", allowed: []string{"sqlite_autoindex_memory_entries_1"}},
		{name: "memory_fts"},
	}
	for _, table := range tables {
		rows, err := db.QueryContext(ctx, "PRAGMA main.index_list('"+table.name+"')")
		if err != nil {
			return err
		}
		for rows.Next() {
			var sequence, partial int
			var name, origin string
			var unique bool
			if scanErr := rows.Scan(&sequence, &name, &unique, &origin, &partial); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			if !slices.Contains(table.allowed, name) {
				_ = rows.Close()
				return fmt.Errorf("%w: index %s", ErrSchemaRefused, name)
			}
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return rowsErr
		}
	}
	return nil
}
