package broker

import (
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

var errInvalidPortalRow = errors.New("invalid portal row")

// PortalActivation is the identity that one committed activation row records.
type PortalActivation struct {
	InstanceID     string
	Alias          string
	RepositoryID   leaf.ResourceID
	Generation     uint64
	TargetDigest   leaf.Digest
	PolicyRevision leaf.Digest
}

// DecodePortalActivation decodes the target and payload of one EventPortalActivated row.
func DecodePortalActivation(target string, raw []byte) (PortalActivation, error) {
	payload, err := decodePortalPayload(raw)
	if err != nil {
		return PortalActivation{}, err
	}
	targetDigest, targetErr := leaf.ParseDigest(payload.TargetDigest)
	policyRevision, policyErr := leaf.ParseDigest(payload.PolicyRevision)
	if payload.Op != activateOp || payload.Outcome != outcomeOK || payload.Generation == 0 ||
		!validPortalAlias(payload.Portal) || target != portalResourcePrefix+payload.Portal ||
		targetErr != nil || policyErr != nil {
		return PortalActivation{}, errInvalidPortalRow
	}
	return PortalActivation{
		InstanceID: payload.InstanceID, Alias: payload.Portal, RepositoryID: leaf.ResourceID(target),
		Generation: payload.Generation, TargetDigest: targetDigest, PolicyRevision: policyRevision,
	}, nil
}

// ActivationEndActions returns the actions of the rows that can end an activation.
func ActivationEndActions() [3]string {
	return [3]string{EventPortalActivated, EventPortalDeactivated, EventRequestDenied}
}

// EndedBy reports whether a later row ended the activation. A new activation and a failed activation
// also end it, because both discard the active root. A row that cannot be decoded is an error.
func (a PortalActivation) EndedBy(action string, raw []byte) (bool, error) {
	payload, err := decodePortalPayload(raw)
	if err != nil {
		return false, err
	}
	ends := true
	switch action {
	case EventPortalActivated:
	case EventPortalDeactivated:
		if payload.Outcome != outcomeOK && payload.Outcome != outcomeUnchanged {
			return false, errInvalidPortalRow
		}
		ends = payload.Outcome == outcomeOK
	case EventRequestDenied:
		ends = payload.Op == activateOp && payload.Reason == ReasonActivationFailed
	default:
		return false, errInvalidPortalRow
	}
	if !ends {
		return false, nil
	}
	if !validPortalAlias(payload.Portal) {
		return false, errInvalidPortalRow
	}
	return payload.InstanceID == a.InstanceID && payload.Portal == a.Alias, nil
}

func decodePortalPayload(raw []byte) (portalPayload, error) {
	var payload portalPayload
	if err := schemas.DecodeJSONStruct(raw, &payload, schemas.DefaultLimits(), true); err != nil {
		return portalPayload{}, err
	}
	if payload.InstanceID == "" {
		return portalPayload{}, errInvalidPortalRow
	}
	return payload, nil
}
