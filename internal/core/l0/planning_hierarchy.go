package l0

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Errors of the Specification history rule.
var (
	ErrSpecificationHistory        = errors.New("specification history has no single verified head")
	ErrSpecificationDigestMismatch = errors.New("specification content does not match its digest")
)

// SpecificationRevision binds a decoded immutable Specification to its content bytes and digest.
// The trusted reader supplies both values from the stored content.
type SpecificationRevision struct {
	Content       []byte
	ContentDigest leaf.Digest
	Specification schemas.Specification
}

// ResolveSpecificationHead returns the single head of one verified linear revision history.
// Each revision must match its content digest and share one specification and request identity.
// The chain rejects a fork, cycle, gap or second root.
func ResolveSpecificationHead(revisions []SpecificationRevision) (schemas.Specification, error) {
	index, digests, err := verifySpecificationRevisions(revisions)
	if err != nil {
		return schemas.Specification{}, err
	}
	successor, root, err := linkSpecificationRevisions(revisions, index, digests)
	if err != nil {
		return schemas.Specification{}, err
	}
	head, err := walkSpecificationChain(revisions, successor, root)
	if err != nil {
		return schemas.Specification{}, err
	}
	return revisions[index[head]].Specification, nil
}

func verifySpecificationRevisions(
	revisions []SpecificationRevision,
) (map[leaf.Digest]int, []leaf.Digest, error) {
	if len(revisions) == 0 || len(revisions) > schemas.MaxCollectionEntries {
		return nil, nil, ErrSpecificationHistory
	}
	specificationID := revisions[0].Specification.SpecificationID
	requestID := revisions[0].Specification.RequestID
	if _, err := leaf.ParseSpecificationID(string(specificationID)); err != nil {
		return nil, nil, ErrSpecificationHistory
	}
	if _, err := leaf.ParseRequestID(string(requestID)); err != nil {
		return nil, nil, ErrSpecificationHistory
	}
	index := make(map[leaf.Digest]int, len(revisions))
	digests := make([]leaf.Digest, len(revisions))
	for position, revision := range revisions {
		digest, err := verifySpecificationRevision(revision, specificationID, requestID, index)
		if err != nil {
			return nil, nil, err
		}
		index[digest] = position
		digests[position] = digest
	}
	return index, digests, nil
}

func verifySpecificationRevision(
	revision SpecificationRevision,
	specificationID leaf.SpecificationID,
	requestID leaf.RequestID,
	index map[leaf.Digest]int,
) (leaf.Digest, error) {
	digest, err := leaf.ParseDigest(string(revision.ContentDigest))
	if err != nil || digest != contentDigestOf(revision.Content) {
		return "", ErrSpecificationDigestMismatch
	}
	decoded, err := schemas.DecodeSpecification(revision.Content, schemas.DefaultLimits())
	if err != nil || !reflect.DeepEqual(decoded, revision.Specification) {
		return "", ErrSpecificationHistory
	}
	if _, duplicate := index[digest]; duplicate {
		return "", ErrSpecificationHistory
	}
	if revision.Specification.SpecificationID != specificationID ||
		revision.Specification.RequestID != requestID {
		return "", ErrSpecificationHistory
	}
	return digest, nil
}

func linkSpecificationRevisions(
	revisions []SpecificationRevision, index map[leaf.Digest]int, digests []leaf.Digest,
) (map[leaf.Digest]leaf.Digest, leaf.Digest, error) {
	successor := make(map[leaf.Digest]leaf.Digest, len(revisions))
	roots := 0
	var root leaf.Digest
	for position, revision := range revisions {
		previous := revision.Specification.SupersedesDigest
		if previous.IsAbsent() {
			roots++
			root = digests[position]
			continue
		}
		if _, found := index[previous.Value]; !found || previous.Value == digests[position] {
			return nil, "", ErrSpecificationHistory
		}
		if _, fork := successor[previous.Value]; fork {
			return nil, "", ErrSpecificationHistory
		}
		successor[previous.Value] = digests[position]
	}
	if roots != 1 {
		return nil, "", ErrSpecificationHistory
	}
	return successor, root, nil
}

func walkSpecificationChain(
	revisions []SpecificationRevision, successor map[leaf.Digest]leaf.Digest, root leaf.Digest,
) (leaf.Digest, error) {
	visible := make(map[leaf.Digest]struct{}, len(revisions))
	current := root
	for {
		if _, cycle := visible[current]; cycle {
			return "", ErrSpecificationHistory
		}
		visible[current] = struct{}{}
		next, linked := successor[current]
		if !linked {
			break
		}
		current = next
	}
	if len(visible) != len(revisions) {
		return "", ErrSpecificationHistory
	}
	return current, nil
}

func contentDigestOf(content []byte) leaf.Digest {
	sum := sha256.Sum256(content)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

// ErrPhaseOrder reports a phase set that has no single structural order.
var ErrPhaseOrder = errors.New("phase set has no single structural order")

// OrderPhases returns the phase IDs of one specification in dependency order.
// Ties order by the byte order of the phase ID. The caller supplies one immutable phase set.
func OrderPhases(phases []schemas.Phase) ([]leaf.PhaseID, error) {
	if len(phases) == 0 || len(phases) > schemas.MaxCollectionEntries {
		return nil, ErrPhaseOrder
	}
	if err := validatePhaseSet(phases); err != nil {
		return nil, err
	}
	return sortPhaseOrder(phases)
}

func validatePhaseSet(phases []schemas.Phase) error {
	known, edges, err := validatePhaseNodes(phases)
	if err != nil {
		return err
	}
	if edges > schemas.MaxCollectionEntries {
		return ErrPhaseOrder
	}
	return validatePhaseEdges(phases, known)
}

func validatePhaseNodes(
	phases []schemas.Phase,
) (known map[leaf.PhaseID]schemas.Phase, edges int, err error) {
	specificationID := phases[0].SpecificationID
	known = make(map[leaf.PhaseID]schemas.Phase, len(phases))
	for _, phase := range phases {
		if phase.SpecificationID != specificationID {
			return nil, 0, ErrPhaseOrder
		}
		if _, err := leaf.ParsePhaseID(string(phase.PhaseID)); err != nil {
			return nil, 0, ErrPhaseOrder
		}
		if _, duplicate := known[phase.PhaseID]; duplicate {
			return nil, 0, ErrPhaseOrder
		}
		known[phase.PhaseID] = phase
		edges += len(phase.DependsOn)
	}
	return known, edges, nil
}

func validatePhaseEdges(phases []schemas.Phase, known map[leaf.PhaseID]schemas.Phase) error {
	for _, phase := range phases {
		seen := make(map[leaf.PhaseID]struct{}, len(phase.DependsOn))
		for _, dependency := range phase.DependsOn {
			if dependency == phase.PhaseID {
				return ErrPhaseOrder
			}
			if _, duplicate := seen[dependency]; duplicate {
				return ErrPhaseOrder
			}
			seen[dependency] = struct{}{}
			if _, found := known[dependency]; !found {
				return ErrPhaseOrder
			}
		}
	}
	return nil
}

func sortPhaseOrder(phases []schemas.Phase) ([]leaf.PhaseID, error) {
	indegree := make(map[leaf.PhaseID]int, len(phases))
	successors := make(map[leaf.PhaseID][]leaf.PhaseID, len(phases))
	for _, phase := range phases {
		indegree[phase.PhaseID] = len(phase.DependsOn)
		for _, dependency := range phase.DependsOn {
			successors[dependency] = append(successors[dependency], phase.PhaseID)
		}
	}
	ready := make([]leaf.PhaseID, 0, len(phases))
	for phaseID, count := range indegree {
		if count == 0 {
			ready = append(ready, phaseID)
		}
	}
	order := make([]leaf.PhaseID, 0, len(phases))
	for len(ready) > 0 {
		slices.Sort(ready)
		next := ready[0]
		ready = ready[1:]
		order = append(order, next)
		for _, successor := range successors[next] {
			indegree[successor]--
			if indegree[successor] == 0 {
				ready = append(ready, successor)
			}
		}
	}
	if len(order) != len(phases) {
		return nil, ErrPhaseOrder
	}
	return order, nil
}

// PhasePlanIsStale reports whether the phase pins another Specification revision than the verified head.
// The head must belong to the phase's specification.
func PhasePlanIsStale(
	phase schemas.Phase, currentHeadID leaf.SpecificationID, currentHeadDigest leaf.Digest,
) (bool, error) {
	if _, err := leaf.ParseDigest(string(phase.SpecificationDigest)); err != nil {
		return false, invalidInput("invalid phase specification digest: %v", err)
	}
	if _, err := leaf.ParseSpecificationID(string(currentHeadID)); err != nil {
		return false, invalidInput("invalid current head identity: %v", err)
	}
	if _, err := leaf.ParseDigest(string(currentHeadDigest)); err != nil {
		return false, invalidInput("invalid current head digest: %v", err)
	}
	if phase.SpecificationID != currentHeadID {
		return false, invalidInput("current head belongs to another specification")
	}
	return phase.SpecificationDigest != currentHeadDigest, nil
}
