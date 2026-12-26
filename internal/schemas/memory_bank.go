package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyProject = "project"
)

const (
	keyCategoryMem   = "category"
	keyConfidenceMem = "confidence"
	keyDecisions     = "decisions"
	keyExamples2     = "examples"
)

const (
	// Config keys.
	keyOverview        = "overview"
	keyReferences2     = "references"
	keyDate            = "date"
	keyDecision        = "decision"
	keyRationale       = "rationale"
	keyAlternatives    = "alternatives"
	keyStartedAt       = "started_at"
	keyCompletedAt     = "completed_at"
	keyRunnerID        = "runner_id"
	keyContextFiles    = "context_files"
	keyContextPortals  = "context_portals"
	keyChanges         = "changes"
	keyFilesCreated    = "files_created"
	keyFilesModified   = "files_modified"
	keyFilesDeleted    = "files_deleted"
	keyLessonsLearned  = "lessons_learned"
	keyErrorMessage2   = "error_message"
	keyAmendments      = "amendments"
	keyTrigger         = "trigger"
	keySourceID        = "source_id"
	keyQualityScore    = "quality_score"
	keyApprovedAtMem   = "approved_at"
	keyArchivedAt      = "archived_at"
	keySupersedes      = "supersedes"
	keySupersededBy    = "superseded_by"
	keyLinks           = "links"
	keyTargetID        = "target_id"
	keyExtractedAt     = "extracted_at"
	keyOperation       = "operation"
	keyTargetScope     = "target_scope"
	keyTargetProject   = "target_project"
	keyLearning        = "learning"
	keyReviewedAt      = "reviewed_at"
	keyReviewedBy2     = "reviewed_by"
	keyExecutionID     = "execution_id"
	keyUpdatedAtMem    = "updated_at"
	keyStatistics      = "statistics"
	keyLearnings       = "learnings"
	keyAppliesTo2      = "applies_to"
	keyAlternative     = "alternative"
	keyTotalLearnings  = "total_learnings"
	keyByCategory      = "by_category"
	keyByProject       = "by_project"
	keyLastActivity    = "last_activity"
	keyDeletedAtMem    = "deleted_at"
	keyDeleteReasonMem = "delete_reason"

	// Patterns.
	keyPatterns     = "patterns"
	keyAntiPatterns = "anti_patterns"

	// Other.
	maxLearningDescriptionLength = 2000
	maxLearningTags              = 10
	// Memory.
	maxLearningTitleLength = 100
)

// ExecutionChanges lists the files that an execution touched.
type ExecutionChanges struct {
	FilesCreated  []string `json:"files_created"`
	FilesModified []string `json:"files_modified"`
	FilesDeleted  []string `json:"files_deleted"`
}

// AmendmentSummary summarizes a plan amendment of an execution.
type AmendmentSummary struct {
	ID       string `json:"id"`
	Trigger  string `json:"trigger"`
	Summary  string `json:"summary"`
	Decision string `json:"decision"`
}

// ExecutionMemory is the record of one execution.
type ExecutionMemory struct {
	TraceID        string                    `json:"trace_id"`
	RequestID      string                    `json:"request_id"`
	StartedAt      string                    `json:"started_at"`
	CompletedAt    Field[string]             `json:"completed_at,omitzero"`
	Status         leaf.ExecutionStatus      `json:"status"`
	Portal         string                    `json:"portal"`
	AgentRole      string                    `json:"agent_role"`
	RunnerID       Field[string]             `json:"runner_id,omitzero"`
	Summary        string                    `json:"summary"`
	ContextFiles   []string                  `json:"context_files"`
	ContextPortals []string                  `json:"context_portals"`
	Changes        ExecutionChanges          `json:"changes"`
	LessonsLearned Field[[]string]           `json:"lessons_learned,omitzero"`
	ErrorMessage   Field[string]             `json:"error_message,omitzero"`
	Amendments     Field[[]AmendmentSummary] `json:"amendments,omitzero"`
}

// LearningReference is supporting evidence for a learning.
type LearningReference struct {
	Type leaf.MemoryReferenceType `json:"type"`
	Path string                   `json:"path"`
}

// LearningLink is a typed edge between two learnings.
type LearningLink struct {
	TargetID string `json:"target_id"`
	Type     string `json:"type"`
}

// LearningProvenance says where a learning came from. Retrieval keeps it with the learning so a
// reader can tell a user note from an agent guess or a reviewed document.
type LearningProvenance struct {
	Source   leaf.MemoryBankSource `json:"source"`
	SourceID Field[string]         `json:"source_id,omitzero"`
	Scope    leaf.MemoryScope      `json:"scope"`
	Project  Field[string]         `json:"project,omitzero"`
}

// Learning is one stored learning. Trust is untrusted: the stored document records no review.
type Learning struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	LearningProvenance
	Trust        leaf.ContentTrust              `json:"-"`
	Title        string                         `json:"title"`
	Description  string                         `json:"description"`
	Category     leaf.LearningCategory          `json:"category"`
	Tags         []string                       `json:"tags"`
	Confidence   leaf.ConfidenceAssessmentLevel `json:"confidence"`
	QualityScore Field[float64]                 `json:"quality_score,omitzero"`
	References   Field[[]LearningReference]     `json:"references,omitzero"`
	Status       leaf.MemoryStatus              `json:"status"`
	ApprovedAt   Field[string]                  `json:"approved_at,omitzero"`
	ArchivedAt   Field[string]                  `json:"archived_at,omitzero"`
	Supersedes   Field[string]                  `json:"supersedes,omitzero"`
	SupersededBy Field[string]                  `json:"superseded_by,omitzero"`
	Links        Field[[]LearningLink]          `json:"links,omitzero"`
	DeletedAt    Field[string]                  `json:"deleted_at,omitzero"`
	DeleteReason Field[string]                  `json:"delete_reason,omitzero"`
}

// GlobalPattern is a pattern of the global memory.
type GlobalPattern struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	AppliesTo   []string `json:"applies_to"`
	Examples    []string `json:"examples"`
	Tags        []string `json:"tags"`
}

// GlobalAntiPattern is an anti-pattern of the global memory.
type GlobalAntiPattern struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Reason      string   `json:"reason"`
	Alternative string   `json:"alternative"`
	Tags        []string `json:"tags"`
}

// GlobalMemoryStats counts the learnings of the global memory.
type GlobalMemoryStats struct {
	TotalLearnings float64            `json:"total_learnings"`
	ByCategory     map[string]float64 `json:"by_category"`
	ByProject      map[string]float64 `json:"by_project"`
	LastActivity   string             `json:"last_activity"`
}

// GlobalMemory is the global memory document.
type GlobalMemory struct {
	Version      string              `json:"version"`
	UpdatedAt    string              `json:"updated_at"`
	Learnings    []Learning          `json:"learnings"`
	Patterns     []GlobalPattern     `json:"patterns"`
	AntiPatterns []GlobalAntiPattern `json:"anti_patterns"`
	Statistics   GlobalMemoryStats   `json:"statistics"`
}

// DecodeExecutionMemory decodes one execution memory document under limits.
func DecodeExecutionMemory(raw []byte, limits Limits) (ExecutionMemory, error) {
	value, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return ExecutionMemory{}, err
	}
	return decodeExecutionMemoryValue(value, nil)
}

// DecodeGlobalMemory decodes one global memory document under limits.
func DecodeGlobalMemory(raw []byte, limits Limits) (GlobalMemory, error) {
	value, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return GlobalMemory{}, err
	}
	return decodeGlobalMemoryValue(value, nil)
}

func decodeExecutionChangesValue(val Value, base Path) (ExecutionChanges, error) {
	known := []string{keyFilesCreated, keyFilesModified, keyFilesDeleted}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ExecutionChanges{}, &ValidationError{Issues: issues}
	}
	var out ExecutionChanges
	out.FilesCreated, issues = requireStringSlice(kept, keyFilesCreated, base, issues)
	out.FilesModified, issues = requireStringSlice(kept, keyFilesModified, base, issues)
	out.FilesDeleted, issues = requireStringSlice(kept, keyFilesDeleted, base, issues)
	if len(issues) > 0 {
		return ExecutionChanges{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeAmendmentSummaryValue(val Value, base Path) (AmendmentSummary, error) {
	known := []string{keyID2, keyTrigger, keySummary, keyDecision}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return AmendmentSummary{}, &ValidationError{Issues: issues}
	}
	var out AmendmentSummary
	out.ID, issues = requireUUID(kept, keyID2, base, issues)
	out.Trigger, issues = requireString(kept, keyTrigger, base, issues)
	out.Summary, issues = requireString(kept, keySummary, base, issues)
	out.Decision, issues = requireString(kept, keyDecision, base, issues)
	if len(issues) > 0 {
		return AmendmentSummary{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func executionMemoryKeys() []string {
	return []string{
		keyTraceID, keyRequestIDMem, keyStartedAt, keyCompletedAt, keyStatus, keyPortal, keyAgentRole, keyRunnerID,
		keySummary, keyContextFiles, keyContextPortals, keyChanges, keyLessonsLearned, keyErrorMessage2, keyAmendments,
	}
}

func decodeExecutionMemoryValue(val Value, base Path) (ExecutionMemory, error) {
	kept, issues := decodeObjectKeys(val, executionMemoryKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ExecutionMemory{}, &ValidationError{Issues: issues}
	}
	var out ExecutionMemory
	out.TraceID, issues = requireUUID(kept, keyTraceID, base, issues)
	out.RequestID, issues = requireString(kept, keyRequestIDMem, base, issues)
	out.StartedAt, issues = requireString(kept, keyStartedAt, base, issues)
	out.CompletedAt, issues = optionalStringField(kept, keyCompletedAt, base, issues)
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParseExecutionStatus, base, issues)
	out.Portal, issues = requireString(kept, keyPortal, base, issues)
	out.AgentRole, issues = requireString(kept, keyAgentRole, base, issues)
	out.RunnerID, issues = optionalStringField(kept, keyRunnerID, base, issues)
	out.Summary, issues = requireString(kept, keySummary, base, issues)
	out.ContextFiles, issues = requireStringSlice(kept, keyContextFiles, base, issues)
	out.ContextPortals, issues = requireStringSlice(kept, keyContextPortals, base, issues)
	out.Changes, issues = decodeRequiredObject(kept, keyChanges, base, decodeExecutionChangesValue, issues)
	out.LessonsLearned, issues = optionalStringList(kept, keyLessonsLearned, base, issues)
	out.ErrorMessage, issues = optionalStringField(kept, keyErrorMessage2, base, issues)
	out.Amendments, issues = optionalDecodedList(kept, keyAmendments, base, decodeAmendmentSummaryValue, issues)
	if len(issues) > 0 {
		return ExecutionMemory{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeLearningReferenceValue(val Value, base Path) (LearningReference, error) {
	kept, issues := decodeObjectKeys(val, []string{keyType, keyPath}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return LearningReference{}, &ValidationError{Issues: issues}
	}
	var out LearningReference
	out.Type, issues = requireEnum(kept, keyType, leaf.ParseMemoryReferenceType, base, issues)
	out.Path, issues = requireString(kept, keyPath, base, issues)
	if len(issues) > 0 {
		return LearningReference{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeLearningLinkValue(val Value, base Path) (LearningLink, error) {
	kept, issues := decodeObjectKeys(val, []string{keyTargetID, keyType}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return LearningLink{}, &ValidationError{Issues: issues}
	}
	var out LearningLink
	out.TargetID, issues = requireString(kept, keyTargetID, base, issues)
	out.Type, issues = requireString(kept, keyType, base, issues)
	if len(issues) > 0 {
		return LearningLink{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeProvenance(kept map[string]Value, base Path, issues []Issue) (LearningProvenance, []Issue) {
	var out LearningProvenance
	out.Source, issues = requireEnum(kept, keySource, leaf.ParseMemoryBankSource, base, issues)
	out.SourceID, issues = optionalStringField(kept, keySourceID, base, issues)
	out.Scope, issues = requireEnum(kept, keyScope, leaf.ParseMemoryScope, base, issues)
	out.Project, issues = optionalStringField(kept, keyProject, base, issues)
	return out, issues
}

func decodeLearningText(
	kept map[string]Value,
	base Path,
	issues []Issue,
) (title, description string, next []Issue) {
	title, issues = requireBounded(kept, keyTitle, 0, maxLearningTitleLength, base, issues)
	description, issues = requireBounded(kept, keyDescription, 0, maxLearningDescriptionLength, base, issues)
	return title, description, issues
}

func decodeLearningTags(kept map[string]Value, required bool, base Path, issues []Issue) ([]string, []Issue) {
	var tags []string
	if required {
		tags, issues = requireStringSlice(kept, keyTags, base, issues)
	} else {
		tags, issues = optionalStringSliceDefault(kept, keyTags, []string{}, base, issues)
	}
	if len(tags) > maxLearningTags {
		issues = append(
			issues, Issue{Path: base.Append(KeySeg(keyTags)), Code: IssueTooBig, Message: "must hold at most 10 tags"},
		)
	}
	return tags, issues
}

func learningKeys() []string {
	return []string{
		keyID2, keyCreatedAt, keySource, keySourceID, keyScope, keyProject, keyTitle, keyDescription, keyCategoryMem,
		keyTags, keyConfidenceMem, keyQualityScore, keyReferences2, keyStatus, keyApprovedAtMem, keyArchivedAt,
		keySupersedes, keySupersededBy, keyLinks, keyDeletedAtMem, keyDeleteReasonMem,
	}
}

func decodeLearningValue(val Value, base Path) (Learning, error) {
	kept, issues := decodeObjectKeys(val, learningKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return Learning{}, &ValidationError{Issues: issues}
	}
	var out Learning
	out.ID, issues = requireUUID(kept, keyID2, base, issues)
	out.CreatedAt, issues = requireDateTime(kept, keyCreatedAt, base, issues)
	out.LearningProvenance, issues = decodeProvenance(kept, base, issues)
	out.Title, out.Description, issues = decodeLearningText(kept, base, issues)
	out.Category, issues = requireEnum(kept, keyCategoryMem, leaf.ParseLearningCategory, base, issues)
	out.Tags, issues = decodeLearningTags(kept, true, base, issues)
	out.Confidence, issues = requireEnum(kept, keyConfidenceMem, leaf.ParseConfidenceAssessmentLevel, base, issues)
	out.QualityScore, issues = optionalFloatField(kept, keyQualityScore, rangeFloat(0, 1), base, issues)
	out.References, issues = optionalDecodedList(kept, keyReferences2, base, decodeLearningReferenceValue, issues)
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParseMemoryStatus, base, issues)
	out.ApprovedAt, issues = optionalDateTime(kept, keyApprovedAtMem, base, issues)
	out.ArchivedAt, issues = optionalDateTime(kept, keyArchivedAt, base, issues)
	out.Supersedes, issues = optionalUUID(kept, keySupersedes, base, issues)
	out.SupersededBy, issues = optionalUUID(kept, keySupersededBy, base, issues)
	out.Links, issues = optionalDecodedList(kept, keyLinks, base, decodeLearningLinkValue, issues)
	out.DeletedAt, issues = optionalDateTime(kept, keyDeletedAtMem, base, issues)
	out.DeleteReason, issues = optionalStringField(kept, keyDeleteReasonMem, base, issues)
	if len(issues) > 0 {
		return Learning{}, &ValidationError{Issues: issues}
	}
	out.Trust = leaf.ContentTrustUntrusted
	return out, nil
}

func decodeGlobalPatternValue(val Value, base Path) (GlobalPattern, error) {
	known := []string{keyName, keyDescription, keyAppliesTo2, keyExamples2, keyTags}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return GlobalPattern{}, &ValidationError{Issues: issues}
	}
	var out GlobalPattern
	out.Name, issues = requireString(kept, keyName, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	out.AppliesTo, issues = requireStringSlice(kept, keyAppliesTo2, base, issues)
	out.Examples, issues = requireStringSlice(kept, keyExamples2, base, issues)
	out.Tags, issues = requireStringSlice(kept, keyTags, base, issues)
	if len(issues) > 0 {
		return GlobalPattern{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeGlobalAntiPatternValue(val Value, base Path) (GlobalAntiPattern, error) {
	known := []string{keyName, keyDescription, keyReason, keyAlternative, keyTags}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return GlobalAntiPattern{}, &ValidationError{Issues: issues}
	}
	var out GlobalAntiPattern
	out.Name, issues = requireString(kept, keyName, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	out.Reason, issues = requireString(kept, keyReason, base, issues)
	out.Alternative, issues = requireString(kept, keyAlternative, base, issues)
	out.Tags, issues = requireStringSlice(kept, keyTags, base, issues)
	if len(issues) > 0 {
		return GlobalAntiPattern{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeGlobalStatsValue(val Value, base Path) (GlobalMemoryStats, error) {
	known := []string{keyTotalLearnings, keyByCategory, keyByProject, keyLastActivity}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return GlobalMemoryStats{}, &ValidationError{Issues: issues}
	}
	var out GlobalMemoryStats
	out.TotalLearnings, issues = requireFloatBounded(kept, keyTotalLearnings, floatBounds{}, base, issues)
	out.ByCategory, issues = requireNumberMap(kept, keyByCategory, base, issues)
	out.ByProject, issues = requireNumberMap(kept, keyByProject, base, issues)
	out.LastActivity, issues = requireDateTime(kept, keyLastActivity, base, issues)
	if len(issues) > 0 {
		return GlobalMemoryStats{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeGlobalMemoryValue(val Value, base Path) (GlobalMemory, error) {
	known := []string{keyVersion, keyUpdatedAtMem, keyLearnings, keyPatterns, keyAntiPatterns, keyStatistics}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return GlobalMemory{}, &ValidationError{Issues: issues}
	}
	var out GlobalMemory
	out.Version, issues = requireString(kept, keyVersion, base, issues)
	out.UpdatedAt, issues = requireDateTime(kept, keyUpdatedAtMem, base, issues)
	out.Learnings, issues = decodeRequiredList(kept, keyLearnings, base, decodeLearningValue, issues)
	out.Patterns, issues = decodeRequiredList(kept, keyPatterns, base, decodeGlobalPatternValue, issues)
	out.AntiPatterns, issues = decodeRequiredList(kept, keyAntiPatterns, base, decodeGlobalAntiPatternValue, issues)
	out.Statistics, issues = decodeRequiredObject(kept, keyStatistics, base, decodeGlobalStatsValue, issues)
	if len(issues) > 0 {
		return GlobalMemory{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
