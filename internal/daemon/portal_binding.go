package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EventExecutionPortalRebound records that a run took the portal generation of a new daemon instance.
const EventExecutionPortalRebound = "execution.portal.rebound"

var errInvalidPortalRebound = errors.New("invalid execution.portal.rebound payload")

// PortalReboundState is the strict payload of one execution.portal.rebound row.
type PortalReboundState struct {
	RunID              leaf.RunID      `json:"run_id"`
	Portal             string          `json:"portal"`
	RepositoryID       leaf.ResourceID `json:"repository_id"`
	PreviousGeneration uint64          `json:"previous_generation"`
	PreviousInstanceID string          `json:"previous_instance_id"`
	PortalGeneration   uint64          `json:"portal_generation"`
	InstanceID         string          `json:"instance_id"`
	TargetDigest       leaf.Digest     `json:"target_digest"`
	PolicyRevision     leaf.Digest     `json:"policy_revision"`
}

// DecodePortalReboundState decodes one execution.portal.rebound payload under limits and strict keys.
func DecodePortalReboundState(raw []byte, limits schemas.Limits) (PortalReboundState, error) {
	var state PortalReboundState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PortalReboundState{}, err
	}
	if !validPortalRebound(state) {
		return PortalReboundState{}, errInvalidPortalRebound
	}
	return state, nil
}

func validPortalRebound(state PortalReboundState) bool {
	_, runErr := leaf.ParseRunID(string(state.RunID))
	_, targetErr := leaf.ParseDigest(string(state.TargetDigest))
	_, policyErr := leaf.ParseDigest(string(state.PolicyRevision))
	alias, ok := l0.RepositoryAlias(state.RepositoryID)
	return runErr == nil && targetErr == nil && policyErr == nil && ok && alias == state.Portal &&
		state.PreviousGeneration > 0 && state.PortalGeneration > 0 &&
		attempt.ValidateUUIDv4(state.PreviousInstanceID) == nil &&
		attempt.ValidateUUIDv4(state.InstanceID) == nil && state.InstanceID != state.PreviousInstanceID
}

// runPortalRef returns the portal reference that the run holds now. The result is false when the run has
// no valid binding for the repository of the grant. The Git port still refuses an inactive generation.
func (s *stepExecutor) runPortalRef(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
) (broker.PortalRef, bool, error) {
	binding, found, err := s.cfg.Portals.RunPortalBinding(ctx, runID)
	if err != nil {
		return broker.PortalRef{}, false, err
	}
	if !found || !bindingMatchesGrant(binding, grant) {
		return broker.PortalRef{}, false, nil
	}
	return broker.PortalRef{
		Alias: binding.Alias, Generation: binding.Generation, RepositoryID: binding.RepositoryID,
	}, true, nil
}

func bindingMatchesGrant(binding l1.RunPortalBinding, grant schemas.ApprovalGrant) bool {
	alias, ok := l0.RepositoryAlias(grant.RepositoryID)
	return ok && binding.Alias == alias && binding.RepositoryID == grant.RepositoryID && binding.Generation > 0
}
