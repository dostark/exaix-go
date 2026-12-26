package l1

import (
	"context"

	"github.com/dostark/exaix-go/internal/leaf"
)

// RunPortalBinding is the portal activation that gives a run its generation.
type RunPortalBinding struct {
	Alias          string
	RepositoryID   leaf.ResourceID
	Generation     uint64
	InstanceID     string
	TargetDigest   leaf.Digest
	PolicyRevision leaf.Digest
	// Retired reports that the daemon instance of the activation later ended or replaced it.
	Retired bool
}

// RunPortalReader reads the portal binding of one run from committed rows. A false result means that a
// row is missing, malformed or contradictory. It gives no authority. A failed read is an error.
type RunPortalReader interface {
	RunPortalBinding(ctx context.Context, runID leaf.RunID) (RunPortalBinding, bool, error)
	// EffectPortalGeneration returns the generation that was in force at the intended row of the effect.
	EffectPortalGeneration(
		ctx context.Context, runID leaf.RunID, effectID leaf.EffectID,
	) (uint64, bool, error)
}
