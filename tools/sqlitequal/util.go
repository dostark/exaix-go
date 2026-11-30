package main

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
)

// prepareIDs creates the qualification table on the given file.
func prepareIDs(path string, spec driverSpec) error {
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return execAll(db, "CREATE TABLE IF NOT EXISTS qual(id TEXT PRIMARY KEY)")
}

// countRows opens the file and counts the qualification rows.
func countRows(path string, spec driverSpec) (int64, error) {
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	return scalarInt(db, "SELECT count(*) FROM qual")
}

// scalarText reads one value as text, so integer pragmas compare as strings.
func scalarText(db *sql.DB, query string) (string, error) {
	var value any
	if err := db.QueryRowContext(context.Background(), query).Scan(&value); err != nil {
		return "", err
	}
	switch typed := value.(type) {
	case string:
		return typed, nil
	case []byte:
		return string(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), nil
	case nil:
		return "", nil
	default:
		return fmt.Sprint(typed), nil
	}
}

func scalarInt(db *sql.DB, query string) (int64, error) {
	var value int64
	if err := db.QueryRowContext(context.Background(), query).Scan(&value); err != nil {
		return 0, err
	}
	return value, nil
}

func findDriver(slug string) (driverSpec, bool) {
	for _, spec := range drivers() {
		if spec.Slug == slug {
			return spec, true
		}
	}
	return driverSpec{}, false
}
