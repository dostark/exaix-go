package harness

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

// HandoverPacketInput carries all inputs required to build a bounded HandoverPacket.
type HandoverPacketInput struct {
	RunID               string
	TraceID             string
	HandoverSeq         int
	FailoverCount       int
	TriedHarnesses      []string
	QuestionRoundCount  int
	Trigger             schemas.HandoverTrigger
	FromHarness         string
	ToHarness           string
	Tier                string
	SensitivityTaint    schemas.HandoverTaint
	TaintClearedBy      *string
	Goal                string
	FrozenPlanDigest    string
	RemainingCriteria   []string
	ProtectedPaths      []string
	CheckpointCommitSHA string
	Changes             []l0.TreeChange
	FastProbeStatus     string
	FastProbeTail       string
	LatestEvidenceTail  string
	Discoveries         []string
	ResolvedAnswers     []schemas.HandoverResolvedAnswer
	ReviewAnnotations   []schemas.HandoverReviewAnnotation
	SteeringDirectives  []schemas.HandoverSteeringDirective
	BudgetRemaining     *schemas.HandoverBudget
}

// WorkspaceSnapshotFromChanges derives a deterministic HandoverWorkspaceSnapshot from l0.DiffTrees
// output without invoking git inside the worktree.
func WorkspaceSnapshotFromChanges(changes []l0.TreeChange, checkpointSHA string) schemas.HandoverWorkspaceSnapshot {
	if len(changes) == 0 {
		return schemas.HandoverWorkspaceSnapshot{
			CheckpointCommitSHA: checkpointSHA,
			DiffStat:            "0 files changed",
		}
	}
	seen := make(map[string]struct{}, len(changes))
	dirty := make([]string, 0, len(changes))
	var created, modified, deleted int
	for _, ch := range changes {
		if ch.Path != "" {
			if _, ok := seen[ch.Path]; !ok {
				seen[ch.Path] = struct{}{}
				dirty = append(dirty, ch.Path)
			}
		}
		switch ch.Op {
		case l0.TreeChangeCreate:
			created++
		case l0.TreeChangeModify:
			modified++
		case l0.TreeChangeDelete:
			deleted++
		}
	}
	slices.Sort(dirty)
	return schemas.HandoverWorkspaceSnapshot{
		CheckpointCommitSHA: checkpointSHA,
		DirtyFiles:          dirty,
		DiffStat: fmt.Sprintf(
			"%d files changed (%d created, %d modified, %d deleted)",
			len(dirty), created, modified, deleted,
		),
	}
}

// BuildHandoverPacket constructs, validates, and encodes a canonical HandoverPacket bounded to
// schemas.MaxHandoverPacketBytes (32 KiB). It preserves failover_count, tried_harnesses,
// steering_directives, review_annotations, and workspace_snapshot, trimming only non-critical tail
// fields when needed to fit within 32 KiB.
func BuildHandoverPacket(in HandoverPacketInput) (schemas.HandoverPacket, []byte, error) {
	snapshot := WorkspaceSnapshotFromChanges(in.Changes, in.CheckpointCommitSHA)
	snapshot.FastProbeStatus = in.FastProbeStatus
	snapshot.FastProbeTail = in.FastProbeTail

	var taintCleared *string
	if in.TaintClearedBy != nil {
		v := *in.TaintClearedBy
		taintCleared = &v
	}
	var budget *schemas.HandoverBudget
	if in.BudgetRemaining != nil {
		b := *in.BudgetRemaining
		budget = &b
	}

	pkt := schemas.HandoverPacket{
		SchemaVersion:      schemas.HandoverPacketSchemaVersion,
		RunID:              in.RunID,
		TraceID:            in.TraceID,
		HandoverSeq:        in.HandoverSeq,
		FailoverCount:      in.FailoverCount,
		TriedHarnesses:     slices.Clone(in.TriedHarnesses),
		QuestionRoundCount: in.QuestionRoundCount,
		Trigger:            in.Trigger,
		FromHarness:        in.FromHarness,
		ToHarness:          in.ToHarness,
		Tier:               in.Tier,
		SensitivityTaint:   in.SensitivityTaint,
		TaintClearedBy:     taintCleared,
		Goal:               in.Goal,
		FrozenPlanDigest:   in.FrozenPlanDigest,
		RemainingCriteria:  slices.Clone(in.RemainingCriteria),
		ProtectedPaths:     slices.Clone(in.ProtectedPaths),
		WorkspaceSnapshot:  snapshot,
		LatestEvidenceTail: in.LatestEvidenceTail,
		Discoveries:        slices.Clone(in.Discoveries),
		ResolvedAnswers:    slices.Clone(in.ResolvedAnswers),
		ReviewAnnotations:  slices.Clone(in.ReviewAnnotations),
		SteeringDirectives: slices.Clone(in.SteeringDirectives),
		BudgetRemaining:    budget,
	}

	raw, err := schemas.EncodeHandoverPacket(pkt)
	if err == nil {
		return pkt, raw, nil
	}
	if !isHandoverSizeExceeded(err) {
		return schemas.HandoverPacket{}, nil, err
	}

	// Trim only non-critical tail fields while preserving failover_count, tried_harnesses,
	// steering_directives, review_annotations, and workspace_snapshot metadata.
	trims := []func(*schemas.HandoverPacket){
		func(p *schemas.HandoverPacket) { p.LatestEvidenceTail = "" },
		func(p *schemas.HandoverPacket) { p.WorkspaceSnapshot.FastProbeTail = "" },
		func(p *schemas.HandoverPacket) { p.Discoveries = nil },
	}
	for _, trim := range trims {
		trim(&pkt)
		raw, err = schemas.EncodeHandoverPacket(pkt)
		if err == nil {
			return pkt, raw, nil
		}
		if !isHandoverSizeExceeded(err) {
			return schemas.HandoverPacket{}, nil, err
		}
	}
	return schemas.HandoverPacket{}, nil, err
}

func isHandoverSizeExceeded(err error) bool {
	ve, ok := errors.AsType[*schemas.ValidationError](err)
	if !ok {
		return false
	}
	for _, issue := range ve.Issues {
		if issue.Code == schemas.IssueLimitExceeded {
			return true
		}
	}
	return false
}
