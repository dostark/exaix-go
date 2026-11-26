package l1

import (
	"io/fs"
	"net/url"
	"time"
)

// Seed uses typed time values and deterministic time arithmetic.
func Seed(raw string, at time.Time, wait time.Duration) (time.Time, error) {
	if _, err := url.Parse(raw); err != nil {
		return time.Time{}, err
	}
	if !fs.ValidPath("a") {
		return time.Time{}, fs.ErrInvalid
	}
	parsed, err := time.Parse(time.RFC3339, "2026-01-01T00:00:00Z")
	if err != nil {
		return time.Time{}, err
	}
	return at.Add(wait).Add(time.Unix(0, 0).Sub(parsed)).UTC(), nil
}
