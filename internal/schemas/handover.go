package schemas

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"math"
	"unicode/utf8"
)

const (
	// HandoverPacketSchemaVersion is the supported HandoverPacket schema version.
	HandoverPacketSchemaVersion = 1

	// MaxHandoverPacketBytes is the hard 32 KiB upper bound on a serialized HandoverPacket.
	MaxHandoverPacketBytes = 32 << 10

	// MaxHandoverFailoverHops is the maximum automatic failover hop count (D-270-NG4).
	MaxHandoverFailoverHops = 2
)

// HandoverTrigger identifies why a HandoverPacket was emitted.
type HandoverTrigger string

// HandoverTrigger values are the closed set of handover triggers.
const (
	HandoverTriggerQuotaExceeded  HandoverTrigger = "quota_exceeded"
	HandoverTriggerHumanQuestion  HandoverTrigger = "human_question"
	HandoverTriggerTierEscalation HandoverTrigger = "tier_escalation"
	HandoverTriggerManualSteer    HandoverTrigger = "manual_steer"
)

// ParseHandoverTrigger validates a HandoverTrigger value.
func ParseHandoverTrigger(raw string) (HandoverTrigger, error) {
	switch HandoverTrigger(raw) {
	case HandoverTriggerQuotaExceeded, HandoverTriggerHumanQuestion,
		HandoverTriggerTierEscalation, HandoverTriggerManualSteer:
		return HandoverTrigger(raw), nil
	default:
		return "", fmt.Errorf("invalid handover trigger %q", raw)
	}
}

// HandoverTaint classifies sensitivity taint carried by a HandoverPacket.
type HandoverTaint string

// HandoverTaint values are the closed set of taint classifications.
const (
	HandoverTaintNone      HandoverTaint = "none"
	HandoverTaintLocalOnly HandoverTaint = "local_only"
)

// ParseHandoverTaint validates a HandoverTaint value.
func ParseHandoverTaint(raw string) (HandoverTaint, error) {
	switch HandoverTaint(raw) {
	case HandoverTaintNone, HandoverTaintLocalOnly:
		return HandoverTaint(raw), nil
	default:
		return "", fmt.Errorf("invalid sensitivity_taint %q", raw)
	}
}

// HandoverWorkspaceSnapshot records worktree state at handover time.
type HandoverWorkspaceSnapshot struct {
	CheckpointCommitSHA string   `json:"checkpoint_commit_sha,omitempty"`
	DirtyFiles          []string `json:"dirty_files,omitempty"`
	DiffStat            string   `json:"diff_stat,omitempty"`
	FastProbeStatus     string   `json:"fast_probe_status,omitempty"`
	FastProbeTail       string   `json:"fast_probe_tail,omitempty"`
}

// HandoverResolvedAnswer records one authorized operator answer to a worker questionnaire.
type HandoverResolvedAnswer struct {
	QuestionID     string `json:"question_id"`
	SelectedOption string `json:"selected_option,omitempty"`
	Note           string `json:"note,omitempty"`
	AnsweredBy     string `json:"answered_by"`
}

// HandoverReviewAnnotation records an inline review annotation carried across handover (NG-D31).
type HandoverReviewAnnotation struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Comment string `json:"comment"`
	Author  string `json:"author"`
}

// HandoverSteeringDirective records an operator steering directive carried across handover (NG-D34).
type HandoverSteeringDirective struct {
	Seq       int    `json:"seq"`
	Actor     string `json:"actor"`
	Directive string `json:"directive"`
}

// HandoverBudget records remaining budget caps at handover time.
type HandoverBudget struct {
	MaxUSD         float64 `json:"max_usd"`
	MaxWallSeconds int     `json:"max_wall_seconds"`
}

// HandoverPacket is the bounded, harness-agnostic state transferred on mid-flight failover.
type HandoverPacket struct {
	SchemaVersion      int                         `json:"schema_version"`
	RunID              string                      `json:"run_id"`
	TraceID            string                      `json:"trace_id,omitempty"`
	HandoverSeq        int                         `json:"handover_seq"`
	FailoverCount      int                         `json:"failover_count"`
	TriedHarnesses     []string                    `json:"tried_harnesses"`
	QuestionRoundCount int                         `json:"question_round_count"`
	Trigger            HandoverTrigger             `json:"trigger"`
	FromHarness        string                      `json:"from_harness"`
	ToHarness          string                      `json:"to_harness,omitempty"`
	Tier               string                      `json:"tier"`
	SensitivityTaint   HandoverTaint               `json:"sensitivity_taint"`
	TaintClearedBy     *string                     `json:"taint_cleared_by"`
	Goal               string                      `json:"goal"`
	FrozenPlanDigest   string                      `json:"frozen_plan_digest,omitempty"`
	RemainingCriteria  []string                    `json:"remaining_criteria,omitempty"`
	ProtectedPaths     []string                    `json:"protected_paths,omitempty"`
	WorkspaceSnapshot  HandoverWorkspaceSnapshot   `json:"workspace_snapshot"`
	LatestEvidenceTail string                      `json:"latest_evidence_tail,omitempty"`
	Discoveries        []string                    `json:"discoveries,omitempty"`
	ResolvedAnswers    []HandoverResolvedAnswer    `json:"resolved_answers,omitempty"`
	ReviewAnnotations  []HandoverReviewAnnotation  `json:"review_annotations,omitempty"`
	SteeringDirectives []HandoverSteeringDirective `json:"steering_directives,omitempty"`
	BudgetRemaining    *HandoverBudget             `json:"budget_remaining,omitempty"`
}

// DecodeHandoverPacket decodes and validates a JSON HandoverPacket bounded to MaxHandoverPacketBytes.
func DecodeHandoverPacket(raw []byte, limits Limits) (HandoverPacket, error) {
	if len(raw) > MaxHandoverPacketBytes {
		return HandoverPacket{}, &ValidationError{Issues: []Issue{{
			Code:    IssueLimitExceeded,
			Message: fmt.Sprintf("handover packet size %d exceeds %d bytes", len(raw), MaxHandoverPacketBytes),
		}}}
	}
	if !utf8.Valid(raw) {
		return HandoverPacket{}, &ValidationError{Issues: []Issue{{
			Code: IssueSyntaxError, Message: "handover packet must be valid UTF-8",
		}}}
	}
	bounded := resolveLimits(limits)
	if bounded.MaxDocumentBytes > MaxHandoverPacketBytes {
		bounded.MaxDocumentBytes = MaxHandoverPacketBytes
	}
	var pkt HandoverPacket
	if err := DecodeJSONStruct(raw, &pkt, bounded, true); err != nil {
		return HandoverPacket{}, err
	}
	if err := ValidateHandoverPacket(pkt); err != nil {
		return HandoverPacket{}, err
	}
	return pkt, nil
}

// EncodeHandoverPacket validates and encodes a HandoverPacket, enforcing MaxHandoverPacketBytes.
func EncodeHandoverPacket(pkt HandoverPacket) ([]byte, error) {
	if err := ValidateHandoverPacket(pkt); err != nil {
		return nil, err
	}
	raw, err := jsonv2.Marshal(pkt)
	if err != nil {
		return nil, fmt.Errorf("encode handover packet: %w", err)
	}
	if len(raw) > MaxHandoverPacketBytes {
		return nil, &ValidationError{Issues: []Issue{{
			Code:    IssueLimitExceeded,
			Message: fmt.Sprintf("handover packet size %d exceeds %d bytes", len(raw), MaxHandoverPacketBytes),
		}}}
	}
	return raw, nil
}

// ValidateHandoverPacket checks required fields, closed enums, and bounds on a HandoverPacket.
func ValidateHandoverPacket(pkt HandoverPacket) error {
	var issues []Issue
	issues = validateHandoverCore(pkt, issues)
	issues = validateHandoverExtras(pkt, issues)
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func validateHandoverCore(pkt HandoverPacket, issues []Issue) []Issue {
	if pkt.SchemaVersion != HandoverPacketSchemaVersion {
		issues = append(issues, Issue{
			Path: Path{KeySeg(keySchemaVersion)}, Code: IssueInvalidValue,
			Message: fmt.Sprintf("schema_version must be %d", HandoverPacketSchemaVersion),
		})
	}
	if pkt.RunID == "" || !utf8.ValidString(pkt.RunID) {
		issues = append(issues, Issue{
			Path: Path{KeySeg("run_id")}, Code: IssueInvalidType, Message: msgRequired,
		})
	}
	if pkt.HandoverSeq < 1 {
		issues = append(issues, Issue{
			Path: Path{KeySeg("handover_seq")}, Code: IssueTooSmall, Message: "handover_seq must be at least 1",
		})
	}
	if pkt.FailoverCount < 0 || pkt.FailoverCount > MaxHandoverFailoverHops {
		issues = append(issues, Issue{
			Path: Path{KeySeg("failover_count")}, Code: IssueInvalidValue,
			Message: fmt.Sprintf("failover_count must be between 0 and %d", MaxHandoverFailoverHops),
		})
	}
	if pkt.QuestionRoundCount < 0 {
		issues = append(issues, Issue{
			Path: Path{KeySeg("question_round_count")}, Code: IssueTooSmall, Message: msgMustBeNonNegative,
		})
	}
	if _, err := ParseHandoverTrigger(string(pkt.Trigger)); err != nil {
		issues = append(issues, Issue{
			Path: Path{KeySeg("trigger")}, Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	if _, err := ParseHandoverTaint(string(pkt.SensitivityTaint)); err != nil {
		issues = append(issues, Issue{
			Path: Path{KeySeg("sensitivity_taint")}, Code: IssueInvalidValue, Message: err.Error(),
		})
	}
	return issues
}

func validateHandoverExtras(pkt HandoverPacket, issues []Issue) []Issue {
	if pkt.FromHarness == "" || !utf8.ValidString(pkt.FromHarness) {
		issues = append(issues, Issue{
			Path: Path{KeySeg("from_harness")}, Code: IssueInvalidType, Message: msgRequired,
		})
	}
	if pkt.Tier == "" || !utf8.ValidString(pkt.Tier) {
		issues = append(issues, Issue{
			Path: Path{KeySeg("tier")}, Code: IssueInvalidType, Message: msgRequired,
		})
	}
	if pkt.Goal == "" || !utf8.ValidString(pkt.Goal) {
		issues = append(issues, Issue{
			Path: Path{KeySeg("goal")}, Code: IssueInvalidType, Message: msgRequired,
		})
	}
	if pkt.BudgetRemaining != nil {
		b := pkt.BudgetRemaining
		if math.IsNaN(b.MaxUSD) || math.IsInf(b.MaxUSD, 0) || b.MaxUSD < 0 {
			issues = append(issues, Issue{
				Path:    Path{KeySeg("budget_remaining"), KeySeg("max_usd")},
				Code:    IssueInvalidValue,
				Message: "max_usd must be finite and non-negative",
			})
		}
		if b.MaxWallSeconds < 0 {
			issues = append(issues, Issue{
				Path:    Path{KeySeg("budget_remaining"), KeySeg("max_wall_seconds")},
				Code:    IssueTooSmall,
				Message: msgMustBeNonNegative,
			})
		}
	}
	return issues
}
