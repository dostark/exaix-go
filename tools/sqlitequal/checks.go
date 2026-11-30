package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

const (
	busyDefaultMs = 5000
	holdMs        = 300
	appendRows    = 1000
	chainRows     = 100000
	fixtureRows   = 10
	fixtureDB     = "ts_journal.db"
	timeLayout    = "2006-01-02T15:04:05.000Z"
	buildChecks   = 2 // the vulnerability and build size checks, which are not runtime checks
	writerCount   = 2
	fieldMark     = 0x1f
	insertQual    = "INSERT INTO qual(id) VALUES (?)"
)

// check is one named result with an optional cross-driver artifact.
type check struct {
	Check
	digest string
}

func pass(name, detail string, metrics ...map[string]any) Check {
	var values map[string]any
	if len(metrics) > 0 {
		values = metrics[0]
	}
	return Check{Name: name, Status: statusPass, Detail: detail, Metrics: values}
}

func fail(name, detail string) Check {
	return Check{Name: name, Status: statusFail, Detail: detail}
}

func unsupported(name, detail string) Check {
	return Check{Name: name, Status: statusUnsupported, Detail: detail}
}

func runtimeSupported() bool {
	return runtime.GOOS == "linux" && runtime.GOARCH == "amd64"
}

// runtimeChecks runs every storage check on linux/amd64.
func runtimeChecks(spec driverSpec, fixturesDir string) ([]check, error) {
	names := checkNames()
	if !runtimeSupported() {
		checks := make([]check, 0, len(names)-buildChecks)
		for _, name := range names[:len(names)-buildChecks] {
			checks = append(checks, check{Check: unsupported(name, "runtime checks run on linux/amd64 only")})
		}
		return checks, nil
	}
	dir, err := os.MkdirTemp("", "sqlitequal-"+spec.Slug+"-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	checks := cheapChecks(spec, fixturesDir, dir)
	return append(checks,
		check{Check: appendRateCheck(spec, dir)},
		check{Check: chainReadCheck(spec, dir)},
	), nil
}

// cheapChecks are the runtime checks that finish quickly enough for the test run.
func cheapChecks(spec driverSpec, fixturesDir, dir string) []check {
	fixture, err := fixtureReadCheck(spec, fixturesDir, dir)
	if err != nil {
		fixture = check{Check: fail(checkFixtureRead, err.Error())}
	}
	return []check{
		fixture,
		{Check: twoWritersCheck(spec, dir)},
		{Check: busyTimeoutCheck(spec, dir, 0)},
		{Check: busyTimeoutCheck(spec, dir, busyDefaultMs)},
		{Check: pragmaCheck(spec, dir)},
		{Check: immediateTxlockCheck(spec, dir)},
		{Check: killCheck(spec, dir)},
		{Check: fts5Check(spec, dir)},
	}
}

func openDB(spec driverSpec, path string, busyMs int) (*sql.DB, error) {
	db, err := sql.Open(spec.Name, dsn(path, busyMs))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func execAll(db *sql.DB, statements ...string) error {
	for _, statement := range statements {
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return nil
}

// fixtureReadCheck compares the CAST timestamp read with the plain read on every stored row, and the
// Go types that the two reads return.
func fixtureReadCheck(spec driverSpec, fixturesDir, dir string) (check, error) {
	// #nosec G304 -- The fixture directory is a tool flag under the repository.
	data, err := os.ReadFile(filepath.Join(fixturesDir, fixtureDB))
	if err != nil {
		return check{}, err
	}
	target := filepath.Join(dir, "fixture.db")
	// #nosec G703 -- The target is a file in a temporary directory of this run.
	if writeErr := os.WriteFile(target, data, filePerm); writeErr != nil {
		return check{}, writeErr
	}
	db, err := openDB(spec, target, busyDefaultMs)
	if err != nil {
		return check{}, err
	}
	defer func() { _ = db.Close() }()
	cast, err := readFixture(db, true)
	if err != nil {
		return check{}, err
	}
	plain, err := readFixture(db, false)
	if err != nil {
		return check{}, err
	}
	return compareReads(cast, plain), nil
}

func compareReads(cast, plain fixtureRead) check {
	switch {
	case cast.stampType != "string":
		return check{Check: fail(checkFixtureRead, "the CAST read returns "+cast.stampType)}
	case cast.digest != plain.digest:
		return check{Check: fail(checkFixtureRead, "the CAST and plain reads differ")}
	case len(cast.times) != fixtureRows:
		return check{Check: fail(checkFixtureRead, "the fixture holds "+strconv.Itoa(len(cast.times))+" rows")}
	}
	for index := range plain.times {
		if plain.times[index] != cast.times[index] {
			detail := "row " + strconv.Itoa(index) + " plain timestamp differs from CAST"
			return check{Check: fail(checkFixtureRead, detail)}
		}
	}
	detail := "10 rows read byte for byte; CAST returns string and a plain read returns " + plain.stampType
	return check{Check: pass(checkFixtureRead, detail), digest: cast.digest}
}

// fixtureRead is one full read of the hashed columns.
type fixtureRead struct {
	digest    string
	times     []string
	stampType string
}

// readFixture reads every hashed column and returns the canonical digest and the timestamps.
func readFixture(db *sql.DB, castTimestamp bool) (fixtureRead, error) {
	column := "timestamp"
	if castTimestamp {
		column = "CAST(timestamp AS TEXT)"
	}
	// #nosec G202 -- The column is one of two fixed expressions.
	query := "SELECT id, trace_id, actor, action_type, " + column +
		", payload, prev_hash, row_hash FROM activity ORDER BY rowid"
	rows, err := db.QueryContext(context.Background(), query)
	if err != nil {
		return fixtureRead{}, err
	}
	defer func() { _ = rows.Close() }()
	hasher := sha256.New()
	read := fixtureRead{times: make([]string, 0, fixtureRows)}
	for rows.Next() {
		if rowErr := readFixtureRow(rows, hasher, &read); rowErr != nil {
			return fixtureRead{}, rowErr
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return fixtureRead{}, rowsErr
	}
	read.digest = hex.EncodeToString(hasher.Sum(nil))
	return read, nil
}

func readFixtureRow(rows *sql.Rows, hasher hash.Hash, read *fixtureRead) error {
	var id, trace, actor, action, payload, prev, rowHash sql.NullString
	var stamp any
	if err := rows.Scan(&id, &trace, &actor, &action, &stamp, &payload, &prev, &rowHash); err != nil {
		return err
	}
	text, ok := timestampText(stamp)
	if !ok {
		return fmt.Errorf("row %s holds timestamp type %T", id.String, stamp)
	}
	read.stampType = fmt.Sprintf("%T", stamp)
	read.times = append(read.times, text)
	for _, value := range []sql.NullString{id, trace, actor, action} {
		writeField(hasher, value.String)
	}
	writeField(hasher, text)
	for _, value := range []sql.NullString{payload, prev, rowHash} {
		if value.Valid {
			writeField(hasher, value.String)
		} else {
			writeField(hasher, "\x00")
		}
	}
	return nil
}

func writeField(hasher hash.Hash, value string) {
	_, _ = hasher.Write([]byte(value))
	_, _ = hasher.Write([]byte{fieldMark})
}

func timestampText(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case []byte:
		return string(typed), true
	case time.Time:
		return typed.UTC().Format(timeLayout), true
	default:
		return "", false
	}
}

// twoWritersCheck releases two writer processes at once and requires both commits.
func twoWritersCheck(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "two-writers.db")
	if err := prepareIDs(path, spec); err != nil {
		return fail(checkTwoWriters, err.Error())
	}
	first, firstStdin, err := startWriter(spec, path, "first")
	if err != nil {
		return fail(checkTwoWriters, err.Error())
	}
	second, secondStdin, err := startWriter(spec, path, "second")
	if err != nil {
		_ = first.Process.Kill()
		return fail(checkTwoWriters, err.Error())
	}
	_, _ = firstStdin.Write([]byte{1})
	_, _ = secondStdin.Write([]byte{1})
	firstErr := first.Wait()
	secondErr := second.Wait()
	if firstErr != nil || secondErr != nil {
		return fail(checkTwoWriters, fmt.Sprintf("writer exits: %v, %v", firstErr, secondErr))
	}
	count, err := countRows(path, spec)
	if err != nil {
		return fail(checkTwoWriters, err.Error())
	}
	if count != writerCount {
		return fail(checkTwoWriters, fmt.Sprintf("%d rows committed, expected %d", count, writerCount))
	}
	return pass(checkTwoWriters, "two immediate writers committed in turn", map[string]any{"rows": count})
}

// busyTimeoutCheck records the busy result at one timeout.
func busyTimeoutCheck(spec driverSpec, dir string, busyMs int) Check {
	name := checkBusyZero
	if busyMs != 0 {
		name = "busy_timeout_" + strconv.Itoa(busyMs)
	}
	path := filepath.Join(dir, name+".db")
	if err := prepareIDs(path, spec); err != nil {
		return fail(name, err.Error())
	}
	blocker, err := openDB(spec, path, 0)
	if err != nil {
		return fail(name, err.Error())
	}
	defer func() { _ = blocker.Close() }()
	tx, err := blocker.BeginTx(context.Background(), nil)
	if err != nil {
		return fail(name, err.Error())
	}
	if _, err = tx.ExecContext(context.Background(), "SELECT 1"); err != nil {
		_ = tx.Rollback()
		return fail(name, err.Error())
	}
	waiter, err := openDB(spec, path, busyMs)
	if err != nil {
		_ = tx.Rollback()
		return fail(name, err.Error())
	}
	defer func() { _ = waiter.Close() }()
	started := time.Now()
	if busyMs == 0 {
		_, insertErr := waiter.ExecContext(context.Background(), "INSERT INTO qual(id) VALUES (?)", "zero")
		_ = tx.Rollback()
		if insertErr == nil {
			return fail(name, "a second writer acquired the lock with no timeout")
		}
		if !isBusy(insertErr) {
			return fail(name, "the second writer failed without the busy code: "+insertErr.Error())
		}
		return pass(name, "the second writer failed with the lock held", nil)
	}
	go func() {
		time.Sleep(holdMs * time.Millisecond)
		_ = tx.Commit()
	}()
	_, insertErr := waiter.ExecContext(context.Background(), "INSERT INTO qual(id) VALUES (?)", "waiting")
	elapsed := time.Since(started)
	if insertErr != nil {
		return fail(name, insertErr.Error())
	}
	if elapsed < holdMs*time.Millisecond/2 {
		return fail(name, "the second writer did not wait for the lock")
	}
	return pass(name, "the second writer waited and committed", map[string]any{
		"wait_ms": elapsed.Milliseconds(),
	})
}

// pragmaCheck reads each connection setting back on two connections held at once.
func pragmaCheck(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "pragmas.db")
	first, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return fail(checkPragmas, err.Error())
	}
	defer func() { _ = first.Close() }()
	second, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return fail(checkPragmas, err.Error())
	}
	defer func() { _ = second.Close() }()
	want := map[string]string{
		"journal_mode":   "wal",
		"foreign_keys":   "1",
		"busy_timeout":   strconv.Itoa(busyDefaultMs),
		"synchronous":    "2",
		"trusted_schema": "0",
	}
	got := map[string]string{}
	for name, db := range map[string]*sql.DB{"first": first, "second": second} {
		for pragma, expected := range want {
			value, readErr := scalarText(db, "PRAGMA "+pragma)
			if readErr != nil {
				return fail(checkPragmas, name+" "+pragma+": "+readErr.Error())
			}
			if value != expected {
				return fail(checkPragmas, name+" "+pragma+" is "+value+", want "+expected)
			}
			got[name+"."+pragma] = value
		}
	}
	return pass(checkPragmas, "five settings read back on two connections", map[string]any{"settings": got})
}

// immediateTxlockCheck proves BEGIN takes the write lock before the first write.
func immediateTxlockCheck(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "txlock.db")
	if err := prepareIDs(path, spec); err != nil {
		return fail(checkImmediateTxlock, err.Error())
	}
	blocker, err := openDB(spec, path, 0)
	if err != nil {
		return fail(checkImmediateTxlock, err.Error())
	}
	defer func() { _ = blocker.Close() }()
	tx, err := blocker.BeginTx(context.Background(), nil)
	if err != nil {
		return fail(checkImmediateTxlock, err.Error())
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(context.Background(), "SELECT 1"); err != nil {
		return fail(checkImmediateTxlock, err.Error())
	}
	other, err := openDB(spec, path, 0)
	if err != nil {
		return fail(checkImmediateTxlock, err.Error())
	}
	defer func() { _ = other.Close() }()
	if _, err = other.ExecContext(context.Background(), "INSERT INTO qual(id) VALUES (?)", "other"); err == nil {
		return fail(checkImmediateTxlock, "a second writer got the lock before the transaction wrote")
	}
	return pass(checkImmediateTxlock, "the transaction held the write lock from BEGIN", nil)
}

// killCheck kills a writer between INSERT and COMMIT and reopens the file.
func killCheck(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "killed.db")
	if err := prepareIDs(path, spec); err != nil {
		return fail(checkKill, err.Error())
	}
	command, stdout, err := startKillWriter(spec, path)
	if err != nil {
		return fail(checkKill, err.Error())
	}
	buffer := make([]byte, 1)
	if _, err = stdout.Read(buffer); err != nil {
		_ = command.Process.Kill()
		return fail(checkKill, "the writer did not signal: "+err.Error())
	}
	if err = command.Process.Kill(); err != nil {
		return fail(checkKill, err.Error())
	}
	_ = command.Wait()
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return fail(checkKill, err.Error())
	}
	defer func() { _ = db.Close() }()
	integrity, err := scalarText(db, "PRAGMA integrity_check")
	if err != nil {
		return fail(checkKill, err.Error())
	}
	if integrity != "ok" {
		return fail(checkKill, "integrity_check returned "+integrity)
	}
	count, err := scalarInt(db, "SELECT count(*) FROM qual")
	if err != nil {
		return fail(checkKill, err.Error())
	}
	if count != 0 {
		return fail(checkKill, fmt.Sprintf("%d partial rows remained", count))
	}
	return pass(checkKill, "integrity_check is ok and no partial row remained", map[string]any{
		"rows": count,
	})
}

func fts5Check(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "fts.db")
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return fail(checkFTS5, err.Error())
	}
	defer func() { _ = db.Close() }()
	statements := []string{
		"CREATE VIRTUAL TABLE docs USING fts5(body)",
		"INSERT INTO docs(body) VALUES ('hello world')",
	}
	if err = execAll(db, statements...); err != nil {
		return fail(checkFTS5, err.Error())
	}
	count, err := scalarInt(db, "SELECT count(*) FROM docs WHERE docs MATCH 'hello'")
	if err != nil {
		return fail(checkFTS5, err.Error())
	}
	if count != 1 {
		return fail(checkFTS5, fmt.Sprintf("MATCH returned %d rows", count))
	}
	return pass(checkFTS5, "a virtual FTS5 table matched one row", nil)
}

func appendRateCheck(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "append.db")
	if err := prepareIDs(path, spec); err != nil {
		return fail(checkAppendRate, err.Error())
	}
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return fail(checkAppendRate, err.Error())
	}
	defer func() { _ = db.Close() }()
	started := time.Now()
	for index := range appendRows {
		tx, txErr := db.BeginTx(context.Background(), nil)
		if txErr != nil {
			return fail(checkAppendRate, txErr.Error())
		}
		rowID := "row-" + strconv.Itoa(index)
		if _, txErr = tx.ExecContext(context.Background(), insertQual, rowID); txErr != nil {
			_ = tx.Rollback()
			return fail(checkAppendRate, txErr.Error())
		}
		if txErr = tx.Commit(); txErr != nil {
			return fail(checkAppendRate, txErr.Error())
		}
	}
	elapsed := time.Since(started)
	count, err := scalarInt(db, "SELECT count(*) FROM qual")
	if err != nil {
		return fail(checkAppendRate, err.Error())
	}
	if count != appendRows {
		return fail(checkAppendRate, fmt.Sprintf("%d rows committed", count))
	}
	micros := float64(elapsed.Microseconds()) / float64(appendRows)
	return pass(checkAppendRate, "1000 single-row transactions committed", map[string]any{
		"total_ms":   elapsed.Milliseconds(),
		"us_per_row": micros,
		"rows_per_s": float64(appendRows) / elapsed.Seconds(),
	})
}

func chainReadCheck(spec driverSpec, dir string) Check {
	path := filepath.Join(dir, "chain.db")
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return fail(checkChainRead, err.Error())
	}
	defer func() { _ = db.Close() }()
	if err = execAll(db, "CREATE TABLE chain(id TEXT PRIMARY KEY, payload TEXT)"); err != nil {
		return fail(checkChainRead, err.Error())
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return fail(checkChainRead, err.Error())
	}
	statement, err := tx.PrepareContext(context.Background(), "INSERT INTO chain(id, payload) VALUES (?, ?)")
	if err != nil {
		_ = tx.Rollback()
		return fail(checkChainRead, err.Error())
	}
	for index := range chainRows {
		id, payload := "long-"+strconv.Itoa(index), `{"i":`+strconv.Itoa(index)+"}"
		if _, err = statement.ExecContext(context.Background(), id, payload); err != nil {
			_ = statement.Close()
			_ = tx.Rollback()
			return fail(checkChainRead, err.Error())
		}
	}
	if err = statement.Close(); err != nil {
		_ = tx.Rollback()
		return fail(checkChainRead, err.Error())
	}
	if err = tx.Commit(); err != nil {
		return fail(checkChainRead, err.Error())
	}
	started := time.Now()
	rows, err := db.QueryContext(context.Background(), "SELECT id, payload FROM chain ORDER BY rowid")
	if err != nil {
		return fail(checkChainRead, err.Error())
	}
	hasher := sha256.New()
	read := 0
	for rows.Next() {
		var id, payload string
		if err = rows.Scan(&id, &payload); err != nil {
			_ = rows.Close()
			return fail(checkChainRead, err.Error())
		}
		writeField(hasher, id)
		writeField(hasher, payload)
		read++
	}
	_ = rows.Close()
	if err = rows.Err(); err != nil {
		return fail(checkChainRead, err.Error())
	}
	elapsed := time.Since(started)
	if read != chainRows {
		return fail(checkChainRead, fmt.Sprintf("read %d rows", read))
	}
	return pass(checkChainRead, "100000 rows read in rowid order", map[string]any{
		"read_ms":    elapsed.Milliseconds(),
		"rows_per_s": float64(read) / elapsed.Seconds(),
		"digest":     hex.EncodeToString(hasher.Sum(nil)),
	})
}
