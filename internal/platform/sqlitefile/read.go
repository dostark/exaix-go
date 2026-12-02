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
