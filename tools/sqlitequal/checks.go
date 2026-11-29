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
	if !runtimeSupported() {
		checks := make([]check, 0, len(checkNames)-2)
		for _, name := range checkNames[:len(checkNames)-2] {
			checks = append(checks, check{Check: unsupported(name, "runtime checks run on linux/amd64 only")})
		}
		return checks, nil
	}
	dir, err := os.MkdirTemp("", "sqlitequal-"+spec.Slug+"-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var checks []check
	fixture, fixtureErr := fixtureReadCheck(spec, fixturesDir, dir)
	if fixtureErr != nil {
		fixture = check{Check: fail(checkFixtureRead, fixtureErr.Error())}
	}
	checks = append(checks, fixture)
	checks = append(checks, check{Check: twoWritersCheck(spec, dir)})
	checks = append(checks, check{Check: busyTimeoutCheck(spec, dir, 0)})
	checks = append(checks, check{Check: busyTimeoutCheck(spec, dir, busyDefaultMs)})
	checks = append(checks, check{Check: pragmaCheck(spec, dir)})
	checks = append(checks, check{Check: immediateTxlockCheck(spec, dir)})
	checks = append(checks, check{Check: killCheck(spec, dir)})
	checks = append(checks, check{Check: fts5Check(spec, dir)})
	checks = append(checks, check{Check: appendRateCheck(spec, dir)})
	checks = append(checks, check{Check: chainReadCheck(spec, dir)})
	return checks, nil
}

func openDB(spec driverSpec, path string, busyMs int) (*sql.DB, error) {
	db, err := sql.Open(spec.Name, dsn(path, busyMs))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func execAll(db *sql.DB, statements ...string) error {
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return nil
}

// fixtureReadCheck compares the CAST timestamp read with the plain read on every stored row.
func fixtureReadCheck(spec driverSpec, fixturesDir, dir string) (check, error) {
	source := filepath.Join(fixturesDir, fixtureDB)
	data, err := os.ReadFile(source)
	if err != nil {
		return check{}, err
	}
	target := filepath.Join(dir, "fixture.db")
	if err = os.WriteFile(target, data, 0o600); err != nil {
		return check{}, err
	}
	db, err := openDB(spec, target, busyDefaultMs)
	if err != nil {
		return check{}, err
	}
	defer func() { _ = db.Close() }()
	castDigest, castTimes, err := readFixture(db, true)
	if err != nil {
		return check{}, err
	}
	plainDigest, plainTimes, err := readFixture(db, false)
	if err != nil {
		return check{}, err
	}
	if castDigest != plainDigest {
		return check{Check: fail(checkFixtureRead, "the CAST and plain reads differ")}, nil
	}
	if len(castTimes) != fixtureRows {
		return check{Check: fail(checkFixtureRead, "the fixture holds "+strconv.Itoa(len(castTimes))+" rows")}, nil
	}
	for index := range plainTimes {
		if plainTimes[index] != castTimes[index] {
			return check{
				Check: fail(checkFixtureRead, "row "+strconv.Itoa(index)+" plain timestamp differs from CAST"),
			}, nil
		}
	}
	return check{
		Check:  pass(checkFixtureRead, "10 rows read byte for byte; CAST and plain timestamps agree"),
		digest: castDigest,
	}, nil
}

// readFixture reads every hashed column and returns the canonical digest and the timestamps.
func readFixture(db *sql.DB, castTimestamp bool) (string, []string, error) {
	column := "timestamp"
	if castTimestamp {
		column = "CAST(timestamp AS TEXT)"
	}
	query := "SELECT id, trace_id, actor, action_type, " + column +
		", payload, prev_hash, row_hash FROM activity ORDER BY rowid"
	rows, err := db.Query(query)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = rows.Close() }()
	hash := sha256.New()
	times := make([]string, 0, fixtureRows)
	for rows.Next() {
		var id, trace, actor, action, payload sql.NullString
		var prev, rowHash sql.NullString
		var stamp any
		if err = rows.Scan(&id, &trace, &actor, &action, &stamp, &payload, &prev, &rowHash); err != nil {
			return "", nil, err
		}
		text, ok := timestampText(stamp)
		if !ok {
			return "", nil, fmt.Errorf("row %s holds timestamp type %T", id.String, stamp)
		}
		times = append(times, text)
		for _, value := range []sql.NullString{id, trace, actor, action} {
			writeField(hash, value.String)
		}
		writeField(hash, text)
		for _, value := range []sql.NullString{payload, prev, rowHash} {
			if value.Valid {
				writeField(hash, value.String)
			} else {
				writeField(hash, "\x00")
			}
		}
	}
	if err = rows.Err(); err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(hash.Sum(nil)), times, nil
}

func writeField(hasher hash.Hash, value string) {
	_, _ = hasher.Write([]byte(value))
	_, _ = hasher.Write([]byte{0x1f})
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
	if count != 2 {
		return fail(checkTwoWriters, fmt.Sprintf("%d rows committed, expected 2", count))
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
		_, insertErr := waiter.Exec("INSERT INTO qual(id) VALUES (?)", "zero")
		_ = tx.Rollback()
		if insertErr == nil {
			return fail(name, "a second writer acquired the lock with no timeout")
		}
		return pass(name, "the second writer failed with the lock held", nil)
	}
	go func() {
		time.Sleep(holdMs * time.Millisecond)
		_ = tx.Commit()
	}()
	_, insertErr := waiter.Exec("INSERT INTO qual(id) VALUES (?)", "waiting")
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
	if _, err = other.Exec("INSERT INTO qual(id) VALUES (?)", "other"); err == nil {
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
		if _, txErr = tx.Exec("INSERT INTO qual(id) VALUES (?)", "row-"+strconv.Itoa(index)); txErr != nil {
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
	statement, err := tx.Prepare("INSERT INTO chain(id, payload) VALUES (?, ?)")
	if err != nil {
		_ = tx.Rollback()
		return fail(checkChainRead, err.Error())
	}
	for index := range chainRows {
		if _, err = statement.Exec("long-"+strconv.Itoa(index), `{"i":`+strconv.Itoa(index)+"}"); err != nil {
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
	rows, err := db.Query("SELECT id, payload FROM chain ORDER BY rowid")
	if err != nil {
		return fail(checkChainRead, err.Error())
	}
	hash := sha256.New()
	read := 0
	for rows.Next() {
		var id, payload string
		if err = rows.Scan(&id, &payload); err != nil {
			_ = rows.Close()
			return fail(checkChainRead, err.Error())
		}
		writeField(hash, id)
		writeField(hash, payload)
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
		"digest":     hex.EncodeToString(hash.Sum(nil)),
	})
}
