package schemas

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// MaxControlEnvelopeBytes bounds one Surface A control envelope document.
	MaxControlEnvelopeBytes = 32 << 10
	// MaxControlEnvelopeTextChars bounds the summary or context of one control envelope.
	MaxControlEnvelopeTextChars = 2000
	// MaxControlEnvelopeItemChars bounds one list item or short text field.
	MaxControlEnvelopeItemChars = 512
	// MaxControlEnvelopeIDChars bounds one subtask or question identifier.
	MaxControlEnvelopeIDChars = 128
	// MaxControlEnvelopeItems bounds a generic control envelope string list.
	MaxControlEnvelopeItems = 50
	// MaxPlanEnvelopeCriteria bounds the criteria array of one PlanEnvelope.
	MaxPlanEnvelopeCriteria = 50
	// MaxPlanEnvelopeSubtasks bounds the subtasks array of one PlanEnvelope.
	MaxPlanEnvelopeSubtasks = 50
	// MaxPlanEnvelopeGlobs bounds the owned_globs array of one subtask.
	MaxPlanEnvelopeGlobs = 50
	// MaxEscalationEnvelopeQuestions bounds the questions array of one EscalationEnvelope.
	MaxEscalationEnvelopeQuestions = 20
	// MaxEscalationQuestionOptions bounds the options array of one escalation question.
	MaxEscalationQuestionOptions = 20
	// MaxStepOutcomeItems bounds each array of one StepOutcomeEnvelope.
	MaxStepOutcomeItems = 50
)

const (
	keyCriteria              = "criteria"
	keySubtasks              = "subtasks"
	keyTier                  = "tier"
	keyOwnedGlobs            = "owned_globs"
	keyGoal                  = "goal"
	keyQuestions             = "questions"
	keyPrompt                = "prompt"
	keyArtifactPaths         = "artifact_paths"
	keyDiscoveries           = "discoveries"
	keyRequestedDependencies = "requested_dependencies"

	stepResultOutcomeCompleted            = "completed"
	stepResultOutcomeMaxIterationsReached = "max_iterations_reached"
	stepResultOutcomeFailed               = "failed"
	stepAttemptCategoryCompleted          = "completed"
	stepAttemptCategoryRefused            = "refused"
	stepAttemptCategoryFailed             = "failed"
	stepAttemptCategoryCancelled          = "cancelled"
	stepAttemptCategoryQuarantined        = "quarantined"
	stepReasonNeedsDependency             = "needs_dependency"
	stepReasonDependencyUnavailable       = "dependency_unavailable"
	stepReasonNeedsHandover               = "needs_handover"
	stepReasonQuotaExceeded               = "quota_exceeded"
)

// PlanEnvelopeOutcome classifies the executable body of one plan.
type PlanEnvelopeOutcome string

// PlanEnvelopeOutcome values define the closed set of plan classifications.
const (
	PlanEnvelopeOutcomeCodeDelivery       PlanEnvelopeOutcome = "code_delivery"
	PlanEnvelopeOutcomeNonCodeDeliverable PlanEnvelopeOutcome = "non_code_deliverable"
)

// ParsePlanEnvelopeOutcome validates a plan envelope outcome string.
func ParsePlanEnvelopeOutcome(raw string) (PlanEnvelopeOutcome, error) {
	return parseLocalEnum("plan envelope outcome", raw,
		PlanEnvelopeOutcomeCodeDelivery, PlanEnvelopeOutcomeNonCodeDeliverable,
	)
}

// PlanSubtaskTier classifies the workload tier of one planned subtask.
type PlanSubtaskTier string

// PlanSubtaskTier values define the closed set of workload tiers.
const (
	PlanSubtaskTierFast      PlanSubtaskTier = "fast"
	PlanSubtaskTierWorkhorse PlanSubtaskTier = "workhorse"
	PlanSubtaskTierDeep      PlanSubtaskTier = "deep"
	PlanSubtaskTierLocalOnly PlanSubtaskTier = "local_only"
)

// ParsePlanSubtaskTier validates a plan subtask tier string.
func ParsePlanSubtaskTier(raw string) (PlanSubtaskTier, error) {
	return parseLocalEnum("plan subtask tier", raw,
		PlanSubtaskTierFast, PlanSubtaskTierWorkhorse, PlanSubtaskTierDeep, PlanSubtaskTierLocalOnly,
	)
}

// PlanSubtask is one flat subtask summary of a PlanEnvelope.
type PlanSubtask struct {
	ID         string
	Tier       PlanSubtaskTier
	OwnedGlobs []string
	Goal       string
}

// PlanEnvelope is the bounded Surface A classification and summary of one plan.
type PlanEnvelope struct {
	SchemaVersion int
	Outcome       PlanEnvelopeOutcome
	Summary       string
	Criteria      []string
	Subtasks      []PlanSubtask
}

func planEnvelopeKeys() []string {
	return []string{keySchemaVersion, keyOutcomeRecord, keySummary, keyCriteria, keySubtasks}
}

func decodePlanSubtaskValue(val Value, base Path) (PlanSubtask, error) {
	if val.Kind != KindMap {
		return PlanSubtask{}, &ValidationError{
			Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}},
		}
	}
	kept, issues := decodeObjectKeys(
		val, []string{keyID2, keyTier, keyOwnedGlobs, keyGoal}, UnknownKeysStrict, base,
	)
	var out PlanSubtask
	out.ID, issues = requireControlText(kept, keyID2, MaxControlEnvelopeIDChars, base, issues)
	out.Tier, issues = requireEnum(kept, keyTier, ParsePlanSubtaskTier, base, issues)
	out.OwnedGlobs, issues = requireControlTextList(
		kept, keyOwnedGlobs, MaxPlanEnvelopeGlobs, base, issues,
	)
	out.Goal, issues = requireControlText(kept, keyGoal, MaxControlEnvelopeItemChars, base, issues)
	for index, glob := range out.OwnedGlobs {
		if !validOwnedGlob(glob) {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyOwnedGlobs)).Append(IndexSeg(index)),
				Code: IssueInvalidString, Message: msgInvalidPortableRelativePath,
			})
		}
	}
	if len(issues) > 0 {
		return PlanSubtask{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// DecodePlanEnvelope decodes one strict bounded Surface A plan envelope.
func DecodePlanEnvelope(raw []byte) (PlanEnvelope, error) {
	kept, err := decodeControlObject(raw, planEnvelopeKeys())
	if err != nil {
		return PlanEnvelope{}, err
	}
	var out PlanEnvelope
	var issues []Issue
	out.SchemaVersion, issues = requireSchemaVersion(kept, keySchemaVersion, nil, issues)
	out.Outcome, issues = requireEnum(kept, keyOutcomeRecord, ParsePlanEnvelopeOutcome, nil, issues)
	out.Summary, issues = requireControlText(kept, keySummary, MaxControlEnvelopeTextChars, nil, issues)
	out.Criteria, issues = requireControlTextList(kept, keyCriteria, MaxPlanEnvelopeCriteria, nil, issues)
	subtasks, next := decodeRequiredList(kept, keySubtasks, nil, decodePlanSubtaskValue, issues)
	issues = next
	if len(subtasks) > MaxPlanEnvelopeSubtasks {
		issues = append(issues, Issue{
			Path: Path{KeySeg(keySubtasks)}, Code: IssueTooBig,
			Message: fmt.Sprintf("must have at most %d items", MaxPlanEnvelopeSubtasks),
		})
	}
	out.Subtasks = subtasks
	if len(issues) > 0 {
		return PlanEnvelope{}, &ValidationError{Issues: issues}
	}
	if err := validateUniquePlanSubtasks(out.Subtasks); err != nil {
		return PlanEnvelope{}, err
	}
	return out, nil
}

func validateUniquePlanSubtasks(subtasks []PlanSubtask) error {
	seen := make(map[string]struct{}, len(subtasks))
	for index, subtask := range subtasks {
		if _, dup := seen[subtask.ID]; dup {
			return &ValidationError{Issues: []Issue{{
				Path: Path{KeySeg(keySubtasks), IndexSeg(index), KeySeg(keyID2)},
				Code: IssueInvalidValue, Message: "duplicate subtask id",
			}}}
		}
		seen[subtask.ID] = struct{}{}
	}
	return nil
}

// ToPlan applies the classification to an executable plan body. It returns the body
// unchanged and fails closed when the classification and the body disagree.
func (e PlanEnvelope) ToPlan(body Plan) (Plan, error) {
	if err := validatePlanEnvelope(e); err != nil {
		return Plan{}, err
	}
	if _, err := EncodePlan(body); err != nil {
		return Plan{}, invalidSchemaValue("plan envelope plan body")
	}
	hasSteps := body.Steps.IsSet() && len(body.Steps.Value) > 0
	switch e.Outcome {
	case PlanEnvelopeOutcomeCodeDelivery:
		if !hasSteps {
			return Plan{}, invalidSchemaValue("code_delivery plan body without steps")
		}
		if !codeDeliveryMatchesPlan(e, body.Steps.Value) {
			return Plan{}, invalidSchemaValue("code_delivery plan envelope disagrees with plan body")
		}
	case PlanEnvelopeOutcomeNonCodeDeliverable:
		if hasSteps {
			return Plan{}, invalidSchemaValue("non_code_deliverable plan body with steps")
		}
		if len(e.Subtasks) != 0 {
			return Plan{}, invalidSchemaValue("non_code_deliverable plan envelope with subtasks")
		}
	default:
		return Plan{}, invalidSchemaValue("plan envelope outcome")
	}
	return body, nil
}

func codeDeliveryMatchesPlan(envelope PlanEnvelope, steps []PlanStep) bool {
	if len(envelope.Subtasks) != len(steps) {
		return false
	}
	criteria := make([]string, 0)
	for index, step := range steps {
		if envelope.Subtasks[index].ID != "s"+strconv.Itoa(step.Step) {
			return false
		}
		if step.SuccessCriteria.IsSet() {
			criteria = append(criteria, step.SuccessCriteria.Value...)
		}
	}
	return slices.Equal(envelope.Criteria, criteria)
}

// PlanToEnvelope derives the bounded flat envelope of one executable plan body.
func PlanToEnvelope(plan Plan) (PlanEnvelope, error) {
	envelope := PlanEnvelope{SchemaVersion: supportedSchemaVersion}
	if plan.Steps.IsSet() && len(plan.Steps.Value) > 0 {
		envelope.Outcome = PlanEnvelopeOutcomeCodeDelivery
		envelope.Subtasks = make([]PlanSubtask, 0, len(plan.Steps.Value))
		for _, step := range plan.Steps.Value {
			if step.SuccessCriteria.IsSet() {
				envelope.Criteria = append(envelope.Criteria, step.SuccessCriteria.Value...)
			}
			envelope.Subtasks = append(envelope.Subtasks, PlanSubtask{
				ID: "s" + strconv.Itoa(step.Step), Tier: PlanSubtaskTierWorkhorse,
				OwnedGlobs: []string{}, Goal: step.Title,
			})
		}
	} else {
		envelope.Outcome = PlanEnvelopeOutcomeNonCodeDeliverable
		envelope.Subtasks = []PlanSubtask{}
	}
	envelope.Summary = truncateControlText(plan.Description, MaxControlEnvelopeTextChars)
	if err := validatePlanEnvelope(envelope); err != nil {
		return PlanEnvelope{}, err
	}
	if _, err := envelope.ToPlan(plan); err != nil {
		return PlanEnvelope{}, err
	}
	return envelope, nil
}

func validatePlanEnvelope(envelope PlanEnvelope) error {
	if envelope.SchemaVersion != supportedSchemaVersion {
		return invalidSchemaValue("plan envelope schema_version")
	}
	if _, err := ParsePlanEnvelopeOutcome(string(envelope.Outcome)); err != nil {
		return invalidSchemaValue("plan envelope outcome")
	}
	if !validControlTextLen(envelope.Summary, MaxControlEnvelopeTextChars) ||
		len(envelope.Criteria) > MaxPlanEnvelopeCriteria {
		return invalidSchemaValue("plan envelope summary")
	}
	for _, criterion := range envelope.Criteria {
		if !validControlTextLen(criterion, MaxControlEnvelopeItemChars) {
			return invalidSchemaValue("plan envelope criterion")
		}
	}
	if len(envelope.Subtasks) > MaxPlanEnvelopeSubtasks {
		return invalidSchemaValue("plan envelope subtasks")
	}
	for _, subtask := range envelope.Subtasks {
		if err := validatePlanSubtask(subtask); err != nil {
			return err
		}
	}
	return validateUniquePlanSubtasks(envelope.Subtasks)
}

func validatePlanSubtask(subtask PlanSubtask) error {
	if !validControlTextLen(subtask.ID, MaxControlEnvelopeIDChars) ||
		!validControlTextLen(subtask.Goal, MaxControlEnvelopeItemChars) ||
		len(subtask.OwnedGlobs) > MaxPlanEnvelopeGlobs {
		return invalidSchemaValue("plan envelope subtask")
	}
	if _, err := ParsePlanSubtaskTier(string(subtask.Tier)); err != nil {
		return invalidSchemaValue("plan envelope subtask tier")
	}
	for _, glob := range subtask.OwnedGlobs {
		if !validOwnedGlob(glob) {
			return invalidSchemaValue("plan envelope owned glob")
		}
	}
	return nil
}

func validOwnedGlob(glob string) bool {
	if !validControlTextLen(glob, MaxControlEnvelopeItemChars) ||
		strings.ContainsAny(glob, "\\:") || strings.HasPrefix(glob, "/") || strings.HasSuffix(glob, "/") {
		return false
	}
	for part := range strings.SplitSeq(glob, "/") {
		if part == "" || part == "." || part == ".." || isGitComponent(part) {
			return false
		}
	}
	return true
}

func validControlPath(raw string) bool {
	return validControlTextLen(raw, MaxControlEnvelopeItemChars) && canonicalAllowedPath(raw)
}

// EscalationReason classifies why a planning envelope asks for a human decision.
type EscalationReason string

// EscalationReason values define the closed set of escalation envelope reasons.
const (
	EscalationReasonAmbiguity EscalationReason = "ambiguity"
	EscalationReasonDrift     EscalationReason = "drift"
	EscalationReasonPolicy    EscalationReason = "policy"
)

// ParseEscalationReason validates an escalation envelope reason string.
func ParseEscalationReason(raw string) (EscalationReason, error) {
	return parseLocalEnum("escalation reason", raw,
		EscalationReasonAmbiguity, EscalationReasonDrift, EscalationReasonPolicy,
	)
}

// EscalationQuestionKind classifies one escalation question.
type EscalationQuestionKind string

// EscalationQuestionKind values define the closed set of question kinds.
const (
	EscalationQuestionSingleSelect EscalationQuestionKind = "single_select"
	EscalationQuestionMultiSelect  EscalationQuestionKind = "multi_select"
	EscalationQuestionFreeText     EscalationQuestionKind = "free_text"
)

// ParseEscalationQuestionKind validates an escalation question kind string.
func ParseEscalationQuestionKind(raw string) (EscalationQuestionKind, error) {
	return parseLocalEnum("escalation question kind", raw,
		EscalationQuestionSingleSelect, EscalationQuestionMultiSelect, EscalationQuestionFreeText,
	)
}

// EscalationQuestion is one bounded question asked by an escalation envelope.
type EscalationQuestion struct {
	ID      string
	Prompt  string
	Kind    EscalationQuestionKind
	Options []string
}

// EscalationEnvelope is the bounded Surface A wrapper around one persisted escalation.
type EscalationEnvelope struct {
	SchemaVersion int
	Reason        EscalationReason
	Questions     []EscalationQuestion
}

// EscalationEnvelopeInput carries the persisted identity and decision of one conversion.
type EscalationEnvelopeInput struct {
	EscalationID     leaf.EscalationID
	RunID            leaf.RunID
	RequiredDecision RequiredDecision
	Context          string
	NotDone          []string
}

// EscalationEnvelopeResult holds the persisted escalation and its bounded questions.
type EscalationEnvelopeResult struct {
	Escalation Escalation
	Questions  []EscalationQuestion
}

func decodeEscalationQuestionValue(val Value, base Path) (EscalationQuestion, error) {
	if val.Kind != KindMap {
		return EscalationQuestion{}, &ValidationError{
			Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}},
		}
	}
	known := []string{keyID2, keyPrompt, keyKindRecord, keyOptions}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	var out EscalationQuestion
	out.ID, issues = requireControlText(kept, keyID2, MaxControlEnvelopeIDChars, base, issues)
	out.Prompt, issues = requireControlText(kept, keyPrompt, MaxControlEnvelopeItemChars, base, issues)
	out.Kind, issues = requireEnum(kept, keyKindRecord, ParseEscalationQuestionKind, base, issues)
	out.Options, issues = requireControlTextList(
		kept, keyOptions, MaxEscalationQuestionOptions, base, issues,
	)
	if len(issues) > 0 {
		return EscalationQuestion{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// DecodeEscalationEnvelope decodes one strict bounded Surface A escalation envelope.
func DecodeEscalationEnvelope(raw []byte) (EscalationEnvelope, error) {
	kept, err := decodeControlObject(raw, []string{keySchemaVersion, keyReason, keyQuestions})
	if err != nil {
		return EscalationEnvelope{}, err
	}
	var out EscalationEnvelope
	var issues []Issue
	out.SchemaVersion, issues = requireSchemaVersion(kept, keySchemaVersion, nil, issues)
	out.Reason, issues = requireEnum(kept, keyReason, ParseEscalationReason, nil, issues)
	questions, next := decodeRequiredList(kept, keyQuestions, nil, decodeEscalationQuestionValue, issues)
	issues = next
	if len(questions) > MaxEscalationEnvelopeQuestions {
		issues = append(issues, Issue{
			Path: Path{KeySeg(keyQuestions)}, Code: IssueTooBig,
			Message: fmt.Sprintf("must have at most %d items", MaxEscalationEnvelopeQuestions),
		})
	}
	out.Questions = questions
	if len(issues) > 0 {
		return EscalationEnvelope{}, &ValidationError{Issues: issues}
	}
	if err := validateUniqueQuestions(out.Questions); err != nil {
		return EscalationEnvelope{}, err
	}
	return out, nil
}

func validateUniqueQuestions(questions []EscalationQuestion) error {
	seen := make(map[string]struct{}, len(questions))
	for index, question := range questions {
		if _, dup := seen[question.ID]; dup {
			return &ValidationError{Issues: []Issue{{
				Path: Path{KeySeg(keyQuestions), IndexSeg(index), KeySeg(keyID2)},
				Code: IssueInvalidValue, Message: "duplicate question id",
			}}}
		}
		seen[question.ID] = struct{}{}
	}
	return nil
}

// ToEscalation converts the envelope to a persisted escalation and returns its bounded questions.
func (e EscalationEnvelope) ToEscalation(
	in EscalationEnvelopeInput,
) (EscalationEnvelopeResult, error) {
	if err := validateEscalationEnvelope(e); err != nil {
		return EscalationEnvelopeResult{}, err
	}
	kind, err := escalationKindForReason(e.Reason)
	if err != nil {
		return EscalationEnvelopeResult{}, err
	}
	if inputErr := validateEscalationInput(in, kind); inputErr != nil {
		return EscalationEnvelopeResult{}, inputErr
	}
	notDone, err := boundedControlStrings(in.NotDone, MaxControlEnvelopeItems, MaxControlEnvelopeItemChars)
	if err != nil {
		return EscalationEnvelopeResult{}, err
	}
	questions := slices.Clone(e.Questions)
	for index := range questions {
		questions[index].Options = slices.Clone(questions[index].Options)
	}
	return EscalationEnvelopeResult{
		Escalation: Escalation{
			EscalationID: in.EscalationID, RunID: in.RunID, Kind: kind,
			RequiredDecision: in.RequiredDecision, Context: in.Context,
			Options: escalationOptions(e.Questions), NotDone: notDone,
		},
		Questions: questions,
	}, nil
}

func validateEscalationInput(in EscalationEnvelopeInput, kind leaf.EscalationKind) error {
	if _, parseErr := leaf.ParseEscalationID(string(in.EscalationID)); parseErr != nil {
		return invalidSchemaValue("escalation ID")
	}
	if _, parseErr := leaf.ParseRunID(string(in.RunID)); parseErr != nil {
		return invalidSchemaValue("escalation run ID")
	}
	if _, parseErr := leaf.ParseDecisionGate(string(in.RequiredDecision.Gate)); parseErr != nil {
		return invalidSchemaValue("escalation gate")
	}
	if in.RequiredDecision.DecisionID.IsSet() {
		if _, parseErr := leaf.ParseDecisionID(
			string(in.RequiredDecision.DecisionID.Value),
		); parseErr != nil {
			return invalidSchemaValue("escalation decision ID")
		}
	} else if kind.RequiresPlanning() {
		return invalidSchemaValue("planning escalation decision ID")
	}
	if !validControlTextLen(in.Context, MaxControlEnvelopeTextChars) {
		return invalidSchemaValue("escalation context")
	}
	return nil
}

func escalationKindForReason(reason EscalationReason) (leaf.EscalationKind, error) {
	switch reason {
	case EscalationReasonAmbiguity:
		return leaf.EscalationKindInterviewRequired, nil
	case EscalationReasonDrift:
		return leaf.EscalationKindBlocked, nil
	case EscalationReasonPolicy:
		return leaf.EscalationKindApprovalRequired, nil
	default:
		return "", invalidSchemaValue("escalation reason")
	}
}

func escalationOptions(questions []EscalationQuestion) []string {
	options := make([]string, 0)
	seen := make(map[string]struct{})
	for _, question := range questions {
		for _, option := range question.Options {
			if _, dup := seen[option]; dup {
				continue
			}
			seen[option] = struct{}{}
			options = append(options, option)
		}
	}
	return options
}

func validateEscalationEnvelope(envelope EscalationEnvelope) error {
	if envelope.SchemaVersion != supportedSchemaVersion {
		return invalidSchemaValue("escalation envelope schema_version")
	}
	if _, err := ParseEscalationReason(string(envelope.Reason)); err != nil {
		return invalidSchemaValue("escalation envelope reason")
	}
	if len(envelope.Questions) > MaxEscalationEnvelopeQuestions {
		return invalidSchemaValue("escalation envelope questions")
	}
	for _, question := range envelope.Questions {
		if err := validateEscalationQuestion(question); err != nil {
			return err
		}
	}
	return validateUniqueQuestions(envelope.Questions)
}

func validateEscalationQuestion(question EscalationQuestion) error {
	if _, err := ParseEscalationQuestionKind(string(question.Kind)); err != nil {
		return invalidSchemaValue("escalation question kind")
	}
	if !validControlTextLen(question.ID, MaxControlEnvelopeIDChars) ||
		!validControlTextLen(question.Prompt, MaxControlEnvelopeItemChars) ||
		len(question.Options) > MaxEscalationQuestionOptions {
		return invalidSchemaValue("escalation question")
	}
	for _, option := range question.Options {
		if !validControlTextLen(option, MaxControlEnvelopeItemChars) {
			return invalidSchemaValue("escalation question option")
		}
	}
	return nil
}

// StepOutcomeStatus classifies the daemon control outcome of one step attempt.
type StepOutcomeStatus string

// StepOutcomeStatus values define the closed set of step outcome classifications.
const (
	StepOutcomeStatusOK              StepOutcomeStatus = "ok"
	StepOutcomeStatusBlocked         StepOutcomeStatus = "blocked"
	StepOutcomeStatusNeedsHandover   StepOutcomeStatus = "needs_handover"
	StepOutcomeStatusNeedsDependency StepOutcomeStatus = "needs_dependency"
)

// ParseStepOutcomeStatus validates a step outcome status string.
func ParseStepOutcomeStatus(raw string) (StepOutcomeStatus, error) {
	return parseLocalEnum("step outcome status", raw,
		StepOutcomeStatusOK, StepOutcomeStatusBlocked,
		StepOutcomeStatusNeedsHandover, StepOutcomeStatusNeedsDependency,
	)
}

// StepOutcomeEnvelope is the bounded Surface A classification of one step attempt.
type StepOutcomeEnvelope struct {
	SchemaVersion         int
	Status                StepOutcomeStatus
	Summary               string
	ArtifactPaths         []string
	Discoveries           []string
	RequestedDependencies []string
}

// StepAttemptResult carries the classification-relevant fields of worker step_result.json.
type StepAttemptResult struct {
	Outcome string
	Answer  string
	Files   []string
}

// StepTerminalResponse carries the terminal attempt response used for classification.
type StepTerminalResponse struct {
	Category              string
	Reason                string
	RequestedDependencies []string
}

// DecodeStepOutcomeEnvelope decodes one strict bounded Surface A step outcome envelope.
func DecodeStepOutcomeEnvelope(raw []byte) (StepOutcomeEnvelope, error) {
	keys := []string{
		keySchemaVersion, keyStatus, keySummary, keyArtifactPaths, keyDiscoveries, keyRequestedDependencies,
	}
	kept, err := decodeControlObject(raw, keys)
	if err != nil {
		return StepOutcomeEnvelope{}, err
	}
	var out StepOutcomeEnvelope
	var issues []Issue
	out.SchemaVersion, issues = requireSchemaVersion(kept, keySchemaVersion, nil, issues)
	out.Status, issues = requireEnum(kept, keyStatus, ParseStepOutcomeStatus, nil, issues)
	out.Summary, issues = requireControlText(kept, keySummary, MaxControlEnvelopeTextChars, nil, issues)
	out.ArtifactPaths, issues = requireControlTextList(kept, keyArtifactPaths, MaxStepOutcomeItems, nil, issues)
	out.Discoveries, issues = requireControlTextList(kept, keyDiscoveries, MaxStepOutcomeItems, nil, issues)
	out.RequestedDependencies, issues = requireControlTextList(
		kept, keyRequestedDependencies, MaxStepOutcomeItems, nil, issues,
	)
	if len(issues) > 0 {
		return StepOutcomeEnvelope{}, &ValidationError{Issues: issues}
	}
	for index, item := range out.ArtifactPaths {
		if !validControlPath(item) {
			return StepOutcomeEnvelope{}, &ValidationError{Issues: []Issue{{
				Path: Path{KeySeg(keyArtifactPaths), IndexSeg(index)},
				Code: IssueInvalidString, Message: msgInvalidPortableRelativePath,
			}}}
		}
	}
	return out, nil
}

// StepOutcomeFromAttempt classifies an attempt result and terminal response without changing the worker artifact.
func StepOutcomeFromAttempt(
	result StepAttemptResult, terminal StepTerminalResponse,
) (StepOutcomeEnvelope, error) {
	if !validStepResultOutcome(result.Outcome) || !validAttemptCategory(terminal.Category) {
		return StepOutcomeEnvelope{}, invalidSchemaValue("step attempt classification")
	}
	if !utf8.ValidString(result.Answer) {
		return StepOutcomeEnvelope{}, invalidSchemaValue("step result answer")
	}
	if len(result.Files) > MaxStepOutcomeItems {
		return StepOutcomeEnvelope{}, invalidSchemaValue("step result artifact paths")
	}
	for _, path := range result.Files {
		if !validControlPath(path) {
			return StepOutcomeEnvelope{}, invalidSchemaValue("step result artifact path")
		}
	}
	requested := slices.Clone(terminal.RequestedDependencies)
	if requested == nil {
		requested = []string{}
	}
	if len(requested) > MaxStepOutcomeItems {
		return StepOutcomeEnvelope{}, invalidSchemaValue("step requested dependencies")
	}
	for _, dependency := range requested {
		if !validControlTextLen(dependency, MaxControlEnvelopeItemChars) {
			return StepOutcomeEnvelope{}, invalidSchemaValue("step requested dependency")
		}
	}
	status := classifyStepAttempt(result.Outcome, terminal)
	summary := truncateControlText(result.Answer, MaxControlEnvelopeTextChars)
	if strings.TrimSpace(summary) == "" {
		summary = truncateControlText(terminal.Reason, MaxControlEnvelopeTextChars)
	}
	if summary == "" {
		summary = string(status)
	}
	paths := slices.Clone(result.Files)
	if paths == nil {
		paths = []string{}
	}
	return StepOutcomeEnvelope{
		SchemaVersion: supportedSchemaVersion, Status: status, Summary: summary,
		ArtifactPaths: paths, Discoveries: []string{}, RequestedDependencies: requested,
	}, nil
}

func validStepResultOutcome(outcome string) bool {
	switch outcome {
	case stepResultOutcomeCompleted, stepResultOutcomeMaxIterationsReached, stepResultOutcomeFailed:
		return true
	default:
		return false
	}
}

func validAttemptCategory(category string) bool {
	switch category {
	case stepAttemptCategoryCompleted, stepAttemptCategoryRefused, stepAttemptCategoryFailed,
		stepAttemptCategoryCancelled, stepAttemptCategoryQuarantined:
		return true
	default:
		return false
	}
}

func classifyStepAttempt(resultOutcome string, terminal StepTerminalResponse) StepOutcomeStatus {
	switch terminal.Reason {
	case stepReasonNeedsDependency, stepReasonDependencyUnavailable:
		return StepOutcomeStatusNeedsDependency
	case stepReasonNeedsHandover, stepReasonQuotaExceeded,
		string(leaf.ProviderCallsPerMinuteExceeded), string(leaf.ProviderTokensPerHourExceeded),
		string(leaf.ProviderBillingFailed):
		return StepOutcomeStatusNeedsHandover
	}
	if terminal.Category == stepAttemptCategoryCompleted && resultOutcome == stepResultOutcomeCompleted {
		return StepOutcomeStatusOK
	}
	return StepOutcomeStatusBlocked
}

func decodeControlObject(raw []byte, keys []string) (map[string]Value, error) {
	if !utf8.Valid(raw) {
		return nil, invalidSchemaValue("control envelope text")
	}
	value, err := DecodeJSON(raw, controlEnvelopeLimits())
	if err != nil {
		return nil, err
	}
	if value.Kind != KindMap {
		return nil, &ValidationError{
			Issues: []Issue{{Code: IssueInvalidType, Message: msgExpectedObject}},
		}
	}
	kept, issues := decodeObjectKeys(value, keys, UnknownKeysStrict, nil)
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return kept, nil
}

func controlEnvelopeLimits() Limits {
	limits := DefaultLimits()
	if limits.MaxDocumentBytes > MaxControlEnvelopeBytes {
		limits.MaxDocumentBytes = MaxControlEnvelopeBytes
	}
	return limits
}

func requireControlText(
	fields map[string]Value,
	key string,
	maxRunes int,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	return controlTextAt(v, p, maxRunes, issues)
}

func controlTextAt(v Value, p Path, maxRunes int, issues []Issue) (string, []Issue) {
	s, next := boundedString(v, p, 1, maxRunes, issues)
	if len(next) > len(issues) {
		return "", next
	}
	if !validControlText(s) {
		return "", append(next, Issue{
			Path: p, Code: IssueInvalidString, Message: "must not contain control characters",
		})
	}
	return s, next
}

func requireControlTextList(
	fields map[string]Value,
	key string,
	maxItems int,
	base Path,
	issues []Issue,
) ([]string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(v.Items) > maxItems {
		return nil, append(issues, Issue{
			Path: p, Code: IssueTooBig, Message: fmt.Sprintf("must have at most %d items", maxItems),
		})
	}
	out := make([]string, 0, len(v.Items))
	for index, item := range v.Items {
		before := len(issues)
		text, next := controlTextAt(item, p.Append(IndexSeg(index)), MaxControlEnvelopeItemChars, issues)
		issues = next
		if len(issues) > before {
			continue
		}
		out = append(out, text)
	}
	return out, issues
}

func boundedControlStrings(values []string, maxItems, maxRunes int) ([]string, error) {
	if len(values) > maxItems {
		return nil, invalidSchemaValue("escalation not_done")
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !validControlTextLen(value, maxRunes) {
			return nil, invalidSchemaValue("escalation not_done")
		}
		out = append(out, value)
	}
	return out, nil
}

func validControlText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

func validControlTextLen(value string, maxRunes int) bool {
	n := utf8.RuneCountInString(value)
	return n >= 1 && n <= maxRunes && validControlText(value)
}

func truncateControlText(value string, maxRunes int) string {
	var builder strings.Builder
	count := 0
	for _, r := range value {
		if count == maxRunes {
			break
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			r = ' '
		}
		builder.WriteRune(r)
		count++
	}
	return strings.TrimSpace(builder.String())
}
