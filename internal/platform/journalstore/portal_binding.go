package journalstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const portalBindingQuery = "SELECT payload FROM activity WHERE action_type = ? " +
	"AND json_extract(payload, '$.file_sha256') = ? AND json_extract(payload, '$.portal') = ? " +
	"ORDER BY rowid DESC LIMIT 1"

// PortalBinding returns the latest committed binding for one request digest and alias.
func (s *Store) PortalBinding(
	ctx context.Context, digest leaf.Digest, alias string,
) (daemon.PortalBinding, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, portalBindingQuery, daemon.EventRequestPortalBound, digest, alias).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return daemon.PortalBinding{}, false, nil
		}
		return daemon.PortalBinding{}, false, failure(ctx, err, StoreNotJournal)
	}
	var payload struct {
		Portal     string `json:"portal"`
		Generation uint64 `json:"generation"`
		GrantID    string `json:"grant_id"`
		ExpiresAt  string `json:"expires_at"`
		FileSHA256 string `json:"file_sha256"`
	}
	if err = json.Unmarshal([]byte(raw), &payload); err != nil {
		return daemon.PortalBinding{}, false, failure(ctx, err, StoreNotJournal)
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, payload.ExpiresAt)
	if err != nil {
		return daemon.PortalBinding{}, false, failure(ctx, err, StoreNotJournal)
	}
	return daemon.PortalBinding{
		Alias: payload.Portal, Generation: payload.Generation,
		GrantID: leaf.GrantID(payload.GrantID), ExpiresAt: expiresAt,
		FileSHA256: leaf.Digest(payload.FileSHA256),
	}, true, nil
}
