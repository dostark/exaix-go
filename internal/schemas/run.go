package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyAgent = "agent"
)

const (
	// Config keys.
	keyChildRunIDs     = "child_run_ids"
	keyBlueprintRun    = "blueprint"
	keyVersionRun      = "version"
	keyRepository      = "repository"
	keyBaseRef         = "base_ref"
	keyBaseSHA         = "base_sha"
	keyWorkingBranch   = "working_branch"
	keyWorkflowVersion = "workflow_version"
)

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

// Run is one Factory execution of one request against one repository. It is write-once content.
// The state, the claim and the terminal outcome of a run derive from its journal events. Requester
// is a claim.
type Run struct {
	RunID           leaf.RunID
	RequestID       leaf.RequestID
	Deliverable     leaf.DeliverableKind
	SpecificationID Field[leaf.SpecificationID]
	PhaseID         Field[leaf.PhaseID]
	ParentRunID     Field[leaf.RunID]
	ChildRunIDs     []leaf.RunID
	Requester       RunRequesterClaim
	Agent           RunAgent
	Repository      RunRepository
	WorkingBranch   string
	WorkflowVersion string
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
		keyRepository, keyWorkingBranch, keyWorkflowVersion, keyDeliverable,
		keySpecificationID, keyPhaseID,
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
	out.Deliverable, issues = requireEnum(kept, keyDeliverable, leaf.ParseDeliverableKind, base, issues)
	out.SpecificationID, issues = optionalEnumField(kept, keySpecificationID, leaf.ParseSpecificationID, base, issues)
	out.PhaseID, issues = optionalEnumField(kept, keyPhaseID, leaf.ParsePhaseID, base, issues)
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
	if out.PhaseID.IsSet() && out.SpecificationID.IsAbsent() {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyPhaseID)), Code: IssueInvalidValue,
			Message: "a phase link requires a specification link",
		})
	}
	if len(issues) > 0 {
		return Run{}, &ValidationError{Issues: issues}
	}
	return out, nil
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

// EncodeRun emits the canonical wire bytes of one Factory run.
func EncodeRun(in Run) ([]byte, error) {
	fields := []encodeField{
		fieldValue(keySchemaVersion, supportedSchemaVersion),
		fieldValue(keyRunID, string(in.RunID)),
		fieldValue(keyRequestIDMem, string(in.RequestID)),
		fieldOf(keyParentRunID, in.ParentRunID),
	}
	if len(in.ChildRunIDs) > 0 {
		fields = append(fields, fieldValue(keyChildRunIDs, stringIDs(in.ChildRunIDs)))
	}
	fields = append(fields,
		fieldValue(keyRequester, encodeRequester(in.Requester)),
		fieldValue(keyAgent, map[string]any{
			keyBlueprintRun: in.Agent.Blueprint, keyModel: in.Agent.Model, keyVersionRun: in.Agent.Version,
		}),
		fieldValue(keyRepository, map[string]any{
			keyID2: string(in.Repository.ID), keyBaseRef: in.Repository.BaseRef, keyBaseSHA: in.Repository.BaseSHA,
		}),
		fieldValue(keyWorkingBranch, in.WorkingBranch),
		fieldValue(keyWorkflowVersion, in.WorkflowVersion),
		fieldValue(keyDeliverable, string(in.Deliverable)),
		fieldOf(keySpecificationID, in.SpecificationID),
		fieldOf(keyPhaseID, in.PhaseID),
	)
	return encodeValidated(fields, func(raw []byte) error {
		_, err := DecodeRun(raw, DefaultLimits())
		return err
	})
}
