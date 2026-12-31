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
	"AND json_extract(payload, '$.file_sha256') = ? " +
	"AND coalesce(json_extract(payload, '$.alias'), json_extract(payload, '$.portal')) = ? " +
	"ORDER BY rowid DESC LIMIT 1"

const portalSubmissionQuery = "SELECT payload FROM activity WHERE trace_id = ? AND action_type = ? " +
	"ORDER BY rowid DESC LIMIT 1"

// PortalSubmission is the acknowledged identity of a portal request.
type PortalSubmission struct {
	Alias            string       `json:"alias"`
	Portal           string       `json:"portal,omitempty"`
	Generation       uint64       `json:"generation"`
	GrantID          leaf.GrantID `json:"grant_id"`
	ExpiresAt        time.Time    `json:"expires_at"`
	FileSHA256       leaf.Digest  `json:"file_sha256"`
	Created          string       `json:"created,omitempty"`
	PeerUID          *uint32      `json:"peer_uid,omitempty"`
	RequestID        string       `json:"request_id"`
	TraceID          string       `json:"trace_id"`
	SubmittedBaseSHA string       `json:"submitted_base_sha,omitempty"`
}

// Binding returns the grant and request digest from the acknowledged submission.
func (s PortalSubmission) Binding() daemon.PortalBinding {
	return daemon.PortalBinding{
		Alias: s.Alias, Generation: s.Generation, GrantID: s.GrantID,
		ExpiresAt: s.ExpiresAt, FileSHA256: s.FileSHA256,
	}
}

// PortalBinding returns the latest committed binding for one request digest and alias.
func (s *Store) PortalBinding(
	ctx context.Context, digest leaf.Digest, alias string,
) (daemon.PortalBinding, bool, error) {
	row := s.db.QueryRowContext(ctx, portalBindingQuery, daemon.EventRequestPortalBound, digest, alias)
	submission, found, err := readPortalSubmission(ctx, row)
	return submission.Binding(), found, err
}

// PortalSubmission returns the latest acknowledged request identity for the trace.
func (s *Store) PortalSubmission(ctx context.Context, trace string) (PortalSubmission, bool, error) {
	row := s.db.QueryRowContext(ctx, portalSubmissionQuery, trace, daemon.EventRequestPortalBound)
	return readPortalSubmission(ctx, row)
}

func readPortalSubmission(ctx context.Context, row *sql.Row) (PortalSubmission, bool, error) {
	var raw string
	err := row.Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PortalSubmission{}, false, nil
		}
		return PortalSubmission{}, false, failure(ctx, err, StoreNotJournal)
	}
	var payload PortalSubmission
	if err = json.Unmarshal([]byte(raw), &payload); err != nil {
		return PortalSubmission{}, false, failure(ctx, err, StoreNotJournal)
	}
	if payload.Alias == "" {
		payload.Alias = payload.Portal
	}
	if payload.Alias == "" || payload.GrantID == "" || payload.ExpiresAt.IsZero() {
		return PortalSubmission{}, false, failure(ctx, errors.New("invalid portal binding"), StoreNotJournal)
	}
	return payload, true, nil
}
