package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	ingressAdmittedQuery = "SELECT count(*) FROM activity WHERE action_type = 'factory.ingress.admitted' " +
		"AND CASE WHEN json_valid(payload) THEN json_extract(payload, '$.ingress_key') = ? END"
	ingressAdmissionByRunQuery = "SELECT target, payload FROM activity WHERE action_type = ? AND trace_id = ? " +
		"ORDER BY rowid DESC LIMIT 1"
)

// IngressAdmitted reports whether one ingress key already committed in this transaction scope.
func (v *writeTx) IngressAdmitted(ingressKey string) (bool, error) {
	if ingressKey == "" {
		return false, failure(v.ctx, context.Canceled, StoreWriteFailed)
	}
	var count int
	if err := v.tx.QueryRowContext(v.ctx, ingressAdmittedQuery, ingressKey).Scan(&count); err != nil {
		return false, failure(v.ctx, err, StoreWriteFailed)
	}
	return count > 0, nil
}

// IngressAdmissionByRun returns the committed ingress admission row of one run.
func (s *Store) IngressAdmissionByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.IngressAdmissionState, bool, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.IngressAdmissionState{}, false,
			fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	return queryIngressAdmissionByRun(ctx, s.db, runID, StoreNotJournal, nil)
}

func queryIngressAdmissionByRun(
	ctx context.Context, q schemaQueryer, runID leaf.RunID, sqlFallback StoreErrorKind, rec *recorder,
) (l1.IngressAdmissionState, bool, error) {
	var target sql.NullString
	var raw string
	err := q.QueryRowContext(ctx, ingressAdmissionByRunQuery, daemon.EventFactoryIngressAdmitted, string(runID)).
		Scan(&target, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return l1.IngressAdmissionState{}, false, nil
	}
	if err != nil {
		return l1.IngressAdmissionState{}, false, failure(ctx, err, sqlFallback)
	}
	state, decodeErr := l1.DecodeIngressAdmissionState([]byte(raw), schemas.DefaultLimits())
	if decodeErr != nil {
		if rec != nil {
			rec.refused(causeRowMismatch, string(runID))
		}
		return l1.IngressAdmissionState{}, false, failure(ctx, decodeErr, sqlFallback)
	}
	if state.RunID != runID {
		if rec != nil {
			rec.refused(causeRowMismatch, string(runID))
		}
		return l1.IngressAdmissionState{}, false, failure(ctx, l1.ErrJournalRowMismatch, sqlFallback)
	}
	state.RequestFile = target.String
	return state, true, nil
}
