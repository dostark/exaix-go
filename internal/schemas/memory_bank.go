package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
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

// MemoryPattern is a code pattern that a project memory records.
type MemoryPattern struct {
	ID          Field[string]
	Name        string
	Description string
	Examples    []string
	Tags        Field[[]string]
}

// MemoryDecision is an architectural decision that a project memory records.
type MemoryDecision struct {
	ID           Field[string]
	Date         string
	Decision     string
	Rationale    string
	Alternatives Field[[]string]
	Tags         Field[[]string]
}

// MemoryReference points to a file, document or API.
type MemoryReference struct {
	Type        leaf.MemoryReferenceType
	Path        string
	Description string
}

// ProjectMemory is the memory of one portal.
type ProjectMemory struct {
	Portal     string
	Overview   string
	Patterns   []MemoryPattern
	Decisions  []MemoryDecision
	References []MemoryReference
}

// ExecutionChanges lists the files that an execution touched.
type ExecutionChanges struct {
	FilesCreated  []string
	FilesModified []string
	FilesDeleted  []string
}

// AmendmentSummary summarizes a plan amendment of an execution.
type AmendmentSummary struct {
	ID       string
	Trigger  string
	Summary  string
	Decision string
}

// ExecutionMemory is the record of one execution.
type ExecutionMemory struct {
	TraceID        string
	RequestID      string
	StartedAt      string
	CompletedAt    Field[string]
	Status         leaf.ExecutionStatus
	Portal         string
	AgentRole      string
	RunnerID       Field[string]
	Summary        string
	ContextFiles   []string
	ContextPortals []string
	Changes        ExecutionChanges
	LessonsLearned Field[[]string]
	ErrorMessage   Field[string]
	Amendments     Field[[]AmendmentSummary]
}

// LearningReference is supporting evidence for a learning.
type LearningReference struct {
	Type leaf.MemoryReferenceType
	Path string
}

// LearningLink is a typed edge between two learnings.
type LearningLink struct {
	TargetID string
	Type     string
}

// LearningProvenance says where a learning came from. Retrieval keeps it with the learning so a
// reader can tell a user note from an agent guess or a reviewed document.
type LearningProvenance struct {
	Source   leaf.MemoryBankSource
	SourceID Field[string]
	Scope    leaf.MemoryScope
	Project  Field[string]
}

// Learning is one stored learning. Trust is untrusted: the stored document records no review.
type Learning struct {
	LearningProvenance
	Trust        leaf.ContentTrust
	ID           string
	CreatedAt    string
	Title        string
	Description  string
	Category     leaf.LearningCategory
	Tags         []string
	Confidence   leaf.ConfidenceAssessmentLevel
	QualityScore Field[float64]
	References   Field[[]LearningReference]
	Status       leaf.MemoryStatus
	ApprovedAt   Field[string]
	ArchivedAt   Field[string]
	Supersedes   Field[string]
	SupersededBy Field[string]
	Links        Field[[]LearningLink]
	DeletedAt    Field[string]
	DeleteReason Field[string]
}

// GlobalPattern is a pattern of the global memory.
type GlobalPattern struct {
	Name        string
	Description string
	AppliesTo   []string
	Examples    []string
	Tags        []string
}

// GlobalAntiPattern is an anti-pattern of the global memory.
type GlobalAntiPattern struct {
	Name        string
	Description string
	Reason      string
	Alternative string
	Tags        []string
}

// GlobalMemoryStats counts the learnings of the global memory.
type GlobalMemoryStats struct {
	TotalLearnings float64
	ByCategory     map[string]float64
	ByProject      map[string]float64
	LastActivity   string
}

// GlobalMemory is the global memory document.
type GlobalMemory struct {
	Version      string
	UpdatedAt    string
	Learnings    []Learning
	Patterns     []GlobalPattern
	AntiPatterns []GlobalAntiPattern
	Statistics   GlobalMemoryStats
}

// ProposalLearning is the learning inside a memory update proposal. Trust is untrusted when the proposal stands
// alone. The enclosing MemoryUpdateProposal sets it from its review.
type ProposalLearning struct {
	LearningProvenance
	Trust        leaf.ContentTrust
	ID           string
	CreatedAt    string
	Title        string
	Description  string
	Category     leaf.LearningCategory
	Tags         []string
	Confidence   leaf.ConfidenceAssessmentLevel
	QualityScore Field[float64]
	ExtractedAt  Field[string]
	References   Field[[]LearningReference]
}

// MemoryUpdateProposal asks to change the memory. Trust is reviewed_untrusted only when a person approved the
// proposal and recorded the review time. Every other proposal is untrusted, including one that automation approved.
type MemoryUpdateProposal struct {
	Trust         leaf.ContentTrust
	ID            string
	CreatedAt     string
	Operation     leaf.MemoryOperation
	TargetScope   leaf.MemoryScope
	TargetProject Field[string]
	Learning      ProposalLearning
	Reason        string
	AgentRole     string
	ExecutionID   Field[string]
	Status        leaf.MemoryStatus
	ReviewedAt    Field[string]
	ReviewedBy    Field[leaf.ReviewSource]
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

// DecodeLearning decodes one stored learning document under limits.
func DecodeLearning(raw []byte, limits Limits) (Learning, error) {
	value, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Learning{}, err
	}
	return decodeLearningValue(value, nil)
}

func registerMemoryBankDecoders(registry map[string]Decoder) {
	registry["memory_bank.ProjectMemorySchema"] = structuredDecoder(decodeProjectMemoryValue)
	registry["memory_bank.ExecutionMemorySchema"] = structuredDecoder(decodeExecutionMemoryValue)
	registry["memory_bank.LearningSchema"] = structuredDecoder(decodeLearningValue)
	registry["memory_bank.GlobalMemorySchema"] = structuredDecoder(decodeGlobalMemoryValue)
	registry["memory_bank.ProposalLearningSchema"] = structuredDecoder(decodeProposalLearningValue)
	registry["memory_bank.MemoryUpdateProposalSchema"] = structuredDecoder(decodeMemoryUpdateProposalValue)
	registry["memory_bank.SkillTriggersSchema"] = structuredDecoder(decodeSkillTriggersValue)
	registry["memory_bank.SkillQualityCriterionSchema"] = structuredDecoder(decodeSkillQualityCriterionValue)
	registry["memory_bank.SkillCompatibilitySchema"] = structuredDecoder(decodeSkillCompatibilityValue)
}

func decodeMemoryPatternValue(val Value, base Path) (MemoryPattern, error) {
	known := []string{keyID2, keyName, keyDescription, keyExamples2, keyTags}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MemoryPattern{}, &ValidationError{Issues: issues}
	}
	var out MemoryPattern
	out.ID, issues = optionalUUID(kept, keyID2, base, issues)
	out.Name, issues = requireString(kept, keyName, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	out.Examples, issues = requireStringSlice(kept, keyExamples2, base, issues)
	out.Tags, issues = optionalStringList(kept, keyTags, base, issues)
	if len(issues) > 0 {
		return MemoryPattern{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeMemoryDecisionValue(val Value, base Path) (MemoryDecision, error) {
	known := []string{keyID2, keyDate, keyDecision, keyRationale, keyAlternatives, keyTags}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MemoryDecision{}, &ValidationError{Issues: issues}
	}
	var out MemoryDecision
	out.ID, issues = optionalUUID(kept, keyID2, base, issues)
	out.Date, issues = requireString(kept, keyDate, base, issues)
	out.Decision, issues = requireString(kept, keyDecision, base, issues)
	out.Rationale, issues = requireString(kept, keyRationale, base, issues)
	out.Alternatives, issues = optionalStringList(kept, keyAlternatives, base, issues)
	out.Tags, issues = optionalStringList(kept, keyTags, base, issues)
	if len(issues) > 0 {
		return MemoryDecision{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeMemoryReferenceValue(val Value, base Path) (MemoryReference, error) {
	kept, issues := decodeObjectKeys(val, []string{keyType, keyPath, keyDescription}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MemoryReference{}, &ValidationError{Issues: issues}
	}
	var out MemoryReference
	out.Type, issues = requireEnum(kept, keyType, leaf.ParseMemoryReferenceType, base, issues)
	out.Path, issues = requireString(kept, keyPath, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	if len(issues) > 0 {
		return MemoryReference{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeProjectMemoryValue(val Value, base Path) (ProjectMemory, error) {
	known := []string{keyPortal, keyOverview, keyPatterns, keyDecisions, keyReferences2}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ProjectMemory{}, &ValidationError{Issues: issues}
	}
	var out ProjectMemory
	out.Portal, issues = requireString(kept, keyPortal, base, issues)
	out.Overview, issues = requireString(kept, keyOverview, base, issues)
	out.Patterns, issues = decodeRequiredList(kept, keyPatterns, base, decodeMemoryPatternValue, issues)
	out.Decisions, issues = decodeRequiredList(kept, keyDecisions, base, decodeMemoryDecisionValue, issues)
	out.References, issues = decodeRequiredList(kept, keyReferences2, base, decodeMemoryReferenceValue, issues)
	if len(issues) > 0 {
		return ProjectMemory{}, &ValidationError{Issues: issues}
	}
	return out, nil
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

func proposalLearningKeys() []string {
	return []string{
		keyID2, keyCreatedAt, keySource, keySourceID, keyScope, keyProject, keyTitle, keyDescription, keyCategoryMem,
		keyTags, keyConfidenceMem, keyQualityScore, keyExtractedAt, keyReferences2,
	}
}

func decodeProposalLearningValue(val Value, base Path) (ProposalLearning, error) {
	kept, issues := decodeObjectKeys(val, proposalLearningKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ProposalLearning{}, &ValidationError{Issues: issues}
	}
	var out ProposalLearning
	out.ID, issues = requireUUID(kept, keyID2, base, issues)
	out.CreatedAt, issues = requireDateTime(kept, keyCreatedAt, base, issues)
	out.LearningProvenance, issues = decodeProvenance(kept, base, issues)
	out.Title, out.Description, issues = decodeLearningText(kept, base, issues)
	out.Category, issues = requireEnum(kept, keyCategoryMem, leaf.ParseLearningCategory, base, issues)
	out.Tags, issues = decodeLearningTags(kept, false, base, issues)
	out.Confidence, issues = requireEnum(kept, keyConfidenceMem, leaf.ParseConfidenceAssessmentLevel, base, issues)
	out.QualityScore, issues = optionalFloatField(kept, keyQualityScore, rangeFloat(0, 1), base, issues)
	out.ExtractedAt, issues = optionalDateTime(kept, keyExtractedAt, base, issues)
	out.References, issues = optionalDecodedList(kept, keyReferences2, base, decodeLearningReferenceValue, issues)
	if len(issues) > 0 {
		return ProposalLearning{}, &ValidationError{Issues: issues}
	}
	out.Trust = leaf.ContentTrustUntrusted
	return out, nil
}

func memoryUpdateProposalKeys() []string {
	return []string{
		keyID2, keyCreatedAt, keyOperation, keyTargetScope, keyTargetProject, keyLearning, keyReason, keyAgentRole,
		keyExecutionID, keyStatus, keyReviewedAt, keyReviewedBy2,
	}
}

func decodeMemoryUpdateProposalValue(val Value, base Path) (MemoryUpdateProposal, error) {
	kept, issues := decodeObjectKeys(val, memoryUpdateProposalKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MemoryUpdateProposal{}, &ValidationError{Issues: issues}
	}
	var out MemoryUpdateProposal
	out.ID, issues = requireUUID(kept, keyID2, base, issues)
	out.CreatedAt, issues = requireDateTime(kept, keyCreatedAt, base, issues)
	out.Operation, issues = requireEnum(kept, keyOperation, leaf.ParseMemoryOperation, base, issues)
	out.TargetScope, issues = requireEnum(kept, keyTargetScope, leaf.ParseMemoryScope, base, issues)
	out.TargetProject, issues = optionalStringField(kept, keyTargetProject, base, issues)
	out.Learning, issues = decodeRequiredObject(kept, keyLearning, base, decodeProposalLearningValue, issues)
	out.Reason, issues = requireString(kept, keyReason, base, issues)
	out.AgentRole, issues = requireString(kept, keyAgentRole, base, issues)
	out.ExecutionID, issues = optionalStringField(kept, keyExecutionID, base, issues)
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParseMemoryStatus, base, issues)
	out.ReviewedAt, issues = optionalDateTime(kept, keyReviewedAt, base, issues)
	out.ReviewedBy, issues = optionalEnumField(kept, keyReviewedBy2, leaf.ParseReviewSource, base, issues)
	if len(issues) > 0 {
		return MemoryUpdateProposal{}, &ValidationError{Issues: issues}
	}
	out.Trust = classifyProposal(out)
	out.Learning.Trust = out.Trust
	return out, nil
}

// classifyProposal derives the trust level from the review record only. A member of the document that names a
// trust level is an unknown key and is dropped. Automation review gives no evidence of a person's review.
func classifyProposal(p MemoryUpdateProposal) leaf.ContentTrust {
	reviewedByPerson := p.ReviewedBy.IsSet() && p.ReviewedBy.Value == leaf.ReviewSourceUser && p.ReviewedAt.IsSet()
	if p.Status == leaf.MemoryStatusApproved && reviewedByPerson {
		return leaf.ContentTrustReviewedUntrusted
	}
	return leaf.ContentTrustUntrusted
}
