package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyParentRunID     = "parent_run_id"
	keyChildRunIDs     = "child_run_ids"
	keyRequester       = "requester"
	keyTenant          = "tenant"
	keyBlueprintRun    = "blueprint"
	keyVersionRun      = "version"
	keyRepository      = "repository"
	keyBaseRef         = "base_ref"
	keyBaseSHA         = "base_sha"
	keyWorkingBranch   = "working_branch"
	keyWorkflowVersion = "workflow_version"
	keyClaimState      = "claim_state"
	keyTerminalOutcome = "terminal_outcome"

	// Patterns.
	gitRevisionPattern = `^([0-9a-f]{40}|[0-9a-f]{64})$`
)

// RunClaimState tells whether a worker slot holds the run.
type RunClaimState string

// RunClaimState values are the closed set of claim states.
const (
	RunClaimUnclaimed RunClaimState = "unclaimed"
	RunClaimClaimed   RunClaimState = "claimed"
)

// ParseRunClaimState validates a RunClaimState string.
func ParseRunClaimState(raw string) (RunClaimState, error) {
	return parseLocalEnum("run claim state", raw, RunClaimUnclaimed, RunClaimClaimed)
}

// RunRequesterClaim names who a run says requested it. Both names are claims: the admission
// boundary resolves them against trusted bindings. Nothing in this package treats them as an
// identity that can act.
type RunRequesterClaim struct {
	Subject leaf.SubjectID
	Tenant  Field[leaf.TenantID]
}

// RunAgent names the blueprint, model and version that execute a run.
type RunAgent struct {
	Blueprint string
	Model     string
	Version   string
}

// RunRepository names the repository and the base revision of a run.
type RunRepository struct {
	ID      leaf.ResourceID `json:"id"`
	BaseRef string          `json:"base_ref"`
	BaseSHA string          `json:"base_sha"`
}

// Run is one Factory execution of one request against one repository. The orchestrator is the
// only writer of State, ClaimState and TerminalOutcome. Requester is a claim.
type Run struct {
	RunID           leaf.RunID
	RequestID       leaf.RequestID
	ParentRunID     Field[leaf.RunID]
	ChildRunIDs     []leaf.RunID
	Requester       RunRequesterClaim
	Agent           RunAgent
	Repository      RunRepository
	WorkingBranch   string
	WorkflowVersion string
	State           leaf.RunState
	ClaimState      RunClaimState
	TerminalOutcome Field[leaf.RunState]
}

// DecodeRun decodes a persisted run under limits.
func DecodeRun(raw []byte, limits Limits) (Run, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Run{}, err
	}
	return decodeRunValue(val, nil)
}

func decodeRunRequesterValue(val Value, base Path) (RunRequesterClaim, error) {
	kept, issues := decodeObjectKeys(val, []string{keySubject, keyTenant}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RunRequesterClaim{}, &ValidationError{Issues: issues}
	}
	var out RunRequesterClaim
	out.Subject, issues = requireEnum(kept, keySubject, leaf.ParseSubjectID, base, issues)
	out.Tenant, issues = optionalEnumField(kept, keyTenant, leaf.ParseTenantID, base, issues)
	if len(issues) > 0 {
		return RunRequesterClaim{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRunAgentValue(val Value, base Path) (RunAgent, error) {
	known := []string{keyBlueprintRun, keyModel, keyVersionRun}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RunAgent{}, &ValidationError{Issues: issues}
	}
	var out RunAgent
	out.Blueprint, issues = requireBounded(kept, keyBlueprintRun, 1, 0, base, issues)
	out.Model, issues = requireBounded(kept, keyModel, 1, 0, base, issues)
	out.Version, issues = requireBounded(kept, keyVersionRun, 1, 0, base, issues)
	if len(issues) > 0 {
		return RunAgent{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRunRepositoryValue(val Value, base Path) (RunRepository, error) {
	kept, issues := decodeObjectKeys(val, []string{keyID2, keyBaseRef, keyBaseSHA}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RunRepository{}, &ValidationError{Issues: issues}
	}
	var out RunRepository
	out.ID, issues = requireEnum(kept, keyID2, leaf.ParseResourceID, base, issues)
	out.BaseRef, issues = requireBounded(kept, keyBaseRef, 1, 0, base, issues)
	out.BaseSHA, issues = requirePatternString(kept, keyBaseSHA, gitRevisionPattern, base, issues)
	if len(issues) > 0 {
		return RunRepository{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func runKeys() []string {
	return []string{
		keySchemaVersion, keyRunID, keyRequestIDMem, keyParentRunID, keyChildRunIDs, keyRequester, keyAgent,
		keyRepository, keyWorkingBranch, keyWorkflowVersion, keyState, keyClaimState, keyTerminalOutcome,
	}
}

func decodeRunValue(val Value, base Path) (Run, error) {
	kept, issues := decodeObjectKeys(val, runKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Run{}, &ValidationError{Issues: issues}
	}
	var out Run
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	out.RequestID, issues = requireEnum(kept, keyRequestIDMem, leaf.ParseRequestID, base, issues)
	out.ParentRunID, issues = optionalEnumField(kept, keyParentRunID, leaf.ParseRunID, base, issues)
	out.ChildRunIDs = []leaf.RunID{}
	if cv, ok := kept[keyChildRunIDs]; ok {
		out.ChildRunIDs, issues = decodeIDList(cv, base.Append(KeySeg(keyChildRunIDs)), leaf.ParseRunID, issues)
	}
	out.Requester, issues = decodeRequiredObject(kept, keyRequester, base, decodeRunRequesterValue, issues)
	out.Agent, issues = decodeRequiredObject(kept, keyAgent, base, decodeRunAgentValue, issues)
	out.Repository, issues = decodeRequiredObject(kept, keyRepository, base, decodeRunRepositoryValue, issues)
	out.WorkingBranch, issues = requireBounded(kept, keyWorkingBranch, 1, 0, base, issues)
	out.WorkflowVersion, issues = requireBounded(kept, keyWorkflowVersion, 1, 0, base, issues)
	out.State, issues = requireEnum(kept, keyState, leaf.ParseRunState, base, issues)
	out.ClaimState, issues = requireEnum(kept, keyClaimState, ParseRunClaimState, base, issues)
	out.TerminalOutcome, issues = optionalEnumField(kept, keyTerminalOutcome, leaf.ParseRunState, base, issues)
	if len(issues) == 0 {
		issues = validateTerminalOutcome(out, base)
	}
	if len(issues) > 0 {
		return Run{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// validateTerminalOutcome requires a terminal outcome exactly when the run is in a terminal state.
func validateTerminalOutcome(run Run, base Path) []Issue {
	path := base.Append(KeySeg(keyTerminalOutcome))
	terminal := isTerminalRunState(run.State)
	switch {
	case terminal && !run.TerminalOutcome.IsSet():
		return []Issue{{Path: path, Code: IssueCustom, Message: "a terminal run must record its outcome"}}
	case !terminal && run.TerminalOutcome.IsSet():
		return []Issue{{Path: path, Code: IssueCustom, Message: "only a terminal run may record an outcome"}}
	case terminal && run.TerminalOutcome.Value != run.State:
		return []Issue{{Path: path, Code: IssueCustom, Message: "the outcome must equal the terminal state"}}
	}
	return nil
}

// decodeIDList decodes an array of validated reference IDs.
func decodeIDList[T ~string](
	v Value,
	p Path,
	parse func(string) (T, error),
	issues []Issue,
) ([]T, []Issue) {
	return decodeList(v, p, func(item Value, ip Path) (T, error) {
		return parseEnumField(item, ip, parse)
	}, issues)
}
