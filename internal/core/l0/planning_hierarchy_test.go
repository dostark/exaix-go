package l0

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func hierarchyDigest(content string) leaf.Digest {
	sum := sha256.Sum256([]byte(content))
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func hierarchyRevision(
	specificationID, requestID string, previous leaf.Digest, content string,
) SpecificationRevision {
	specification := schemas.Specification{
		SpecificationID: leaf.SpecificationID(specificationID),
		RequestID:       leaf.RequestID(requestID),
		Problem:         content,
	}
	if previous != "" {
		specification.SupersedesDigest = schemas.Set(previous)
	}
	return SpecificationRevision{
		Content: []byte(content), ContentDigest: hierarchyDigest(content), Specification: specification,
	}
}

func TestResolveSpecificationHead(t *testing.T) {
	t.Parallel()

	root := hierarchyRevision("spec-1", "req-1", "", "root")
	second := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "second")
	third := hierarchyRevision("spec-1", "req-1", second.ContentDigest, "third")
	head, err := ResolveSpecificationHead([]SpecificationRevision{root, second, third})
	if err != nil || head.Problem != "third" {
		t.Fatalf("head = %+v, %v", head, err)
	}
	head, err = ResolveSpecificationHead([]SpecificationRevision{third, root, second})
	if err != nil || head.Problem != "third" {
		t.Fatalf("unordered head = %+v, %v", head, err)
	}

	fork := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "fork")
	otherRoot := hierarchyRevision("spec-2", "req-1", "", "other root")
	otherRequest := hierarchyRevision("spec-1", "req-2", root.ContentDigest, "other request")
	cycle := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "cycle")
	cyclicRoot := hierarchyRevision("spec-1", "req-1", cycle.ContentDigest, "cyclic root")
	missing := hierarchyRevision("spec-1", "req-1", hierarchyDigest("absent"), "missing")
	selfLink := hierarchyRevision("spec-1", "req-1", "", "self")
	selfLink.Specification.SupersedesDigest = schemas.Set(selfLink.ContentDigest)
	mismatched := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "mismatched")
	mismatched.ContentDigest = hierarchyDigest("changed")

	for _, test := range []struct {
		name      string
		revisions []SpecificationRevision
		want      error
	}{
		{"empty batch", nil, ErrSpecificationHistory},
		{"too many", make([]SpecificationRevision, schemas.MaxCollectionEntries+1), ErrSpecificationHistory},
		{"mixed specification", []SpecificationRevision{root, otherRoot}, ErrSpecificationHistory},
		{"mixed request", []SpecificationRevision{root, otherRequest}, ErrSpecificationHistory},
		{"fork", []SpecificationRevision{root, second, fork}, ErrSpecificationHistory},
		{"multiple roots", []SpecificationRevision{
			root, second, hierarchyRevision("spec-1", "req-1", "", "second root"),
		}, ErrSpecificationHistory},
		{"missing link", []SpecificationRevision{root, missing}, ErrSpecificationHistory},
		{"cycle", []SpecificationRevision{cycle, cyclicRoot}, ErrSpecificationHistory},
		{"self link", []SpecificationRevision{selfLink}, ErrSpecificationHistory},
		{"duplicate revision", []SpecificationRevision{root, second, second}, ErrSpecificationHistory},
		{"digest mismatch", []SpecificationRevision{root, mismatched}, ErrSpecificationDigestMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			head, err := ResolveSpecificationHead(test.revisions)
			if !errors.Is(err, test.want) || head.SpecificationID != "" {
				t.Fatalf("head = %+v, error = %v, want %v", head, err, test.want)
			}
		})
	}
}
