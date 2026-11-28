package l0

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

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
		digest, err := leaf.ParseDigest(string(revision.ContentDigest))
		if err != nil || digest != contentDigestOf(revision.Content) {
			return nil, nil, ErrSpecificationDigestMismatch
		}
		if _, duplicate := index[digest]; duplicate {
			return nil, nil, ErrSpecificationHistory
		}
		if revision.Specification.SpecificationID != specificationID ||
			revision.Specification.RequestID != requestID {
			return nil, nil, ErrSpecificationHistory
		}
		index[digest] = position
		digests[position] = digest
	}
	return index, digests, nil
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
