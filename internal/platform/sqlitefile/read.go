package sqlitefile

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/url"
	"path/filepath"
	"strconv"

	"github.com/dostark/exaix-go/internal/schemas"

	_ "modernc.org/sqlite" // Register the SQLite driver.
)

const driverName = "sqlite"

// ReadOptions sets the normalized busy timeout and an optional schema admission check.
type ReadOptions struct {
	BusyTimeoutMs float64
	CheckSchema   func(context.Context, *sql.Conn) error
}

// ReadHandle owns the reserved, admitted SQLite connection and its pool.
type ReadHandle struct {
	db   *sql.DB
	conn *sql.Conn
}

// OpenReadOnly checks the SQLite path and reserves a read-only connection.
// The callback checks admission on the same connection the handle will use.
func OpenReadOnly(ctx context.Context, path string, opts ReadOptions) (*ReadHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if pathErr := CheckPath(absolute, false); pathErr != nil {
		return nil, pathErr
	}
	db, err := sql.Open(driverName, readDSN(absolute, opts.BusyTimeoutMs))
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	handle := &ReadHandle{db: db, conn: conn}
	if opts.CheckSchema != nil {
		if err = opts.CheckSchema(ctx, conn); err != nil {
			_ = handle.Close()
			return nil, err
		}
	}
	return handle, nil
}

func readDSN(absolute string, timeout float64) string {
	busy := strconv.FormatInt(BusyTimeoutMs(timeout), 10)
	return FileURI(absolute, url.Values{
		"mode":    {"ro"},
		"_pragma": {"busy_timeout(" + busy + ")", "query_only(1)", "trusted_schema(0)"},
	})
}

// Conn returns the reserved connection that passed the admission check.
func (h *ReadHandle) Conn() *sql.Conn { return h.conn }

// Close releases the reserved connection and closes its pool.
func (h *ReadHandle) Close() error {
	if h == nil {
		return nil
	}
	var connErr error
	if h.conn != nil {
		connErr = h.conn.Close()
		if errors.Is(connErr, sql.ErrConnDone) {
			connErr = nil
		}
	}
	var dbErr error
	if h.db != nil {
		dbErr = h.db.Close()
	}
	return errors.Join(connErr, dbErr)
}

// BusyTimeoutMs normalizes a caller-supplied SQLite busy timeout.
func BusyTimeoutMs(value float64) int64 {
	switch {
	case !(value > 0):
		return schemas.DefaultSQLiteBusyTimeoutMs
	case value >= schemas.MaxSQLiteBusyTimeoutMs:
		return schemas.MaxSQLiteBusyTimeoutMs
	default:
		return max(int64(math.Round(value)), 1)
	}
}

// Queryer is the query surface shared by *sql.DB, *sql.Conn, and *sql.Tx.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// TableColumn describes one column reported by SQLite PRAGMA main.table_info.
type TableColumn struct {
	Name    string
	NotNull bool
	PK      int
}

// TableColumns returns the declared columns of a main-schema table in pragma order.
// Column names are ASCII-lowercased so SQLite case-insensitivity matches without Unicode folding.
func TableColumns(ctx context.Context, q Queryer, table string) ([]TableColumn, error) {
	rows, err := q.QueryContext(ctx, "PRAGMA main.table_info('"+table+"')")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []TableColumn
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if scanErr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); scanErr != nil {
			return nil, scanErr
		}
		cols = append(cols, TableColumn{Name: asciiLower(name), NotNull: notNull != 0, PK: pk})
	}
	return cols, rows.Err()
}

// TableColumnNames returns the ASCII-lowercased column names of a main-schema table.
func TableColumnNames(ctx context.Context, q Queryer, table string) ([]string, error) {
	cols, err := TableColumns(ctx, q, table)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	return names, nil
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
