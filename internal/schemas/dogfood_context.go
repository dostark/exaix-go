package schemas

const (
	keyStepIDCamel    = "stepId"
	keySections       = "sections"
	keySchemaVersion2 = "schemaVersion"
)

const (
	// Config keys.
	keyRecordIDCamel         = "recordId"
	keyExecutionTraceID      = "executionTraceId"
	keyParentTraceID         = "parentTraceId"
	keySequence              = "sequence"
	keyTurn                  = "turn"
	keyAttempt               = "attempt"
	keySurface               = "surface"
	keyOriginalInputSha256   = "originalInputSha256"
	keyPromptText            = "promptText"
	keyPromptSha256          = "promptSha256"
	keyOriginalTokenCount    = "originalTokenCount"
	keyFinalTokenCount       = "finalTokenCount"
	keyTokenSource           = "tokenSource"
	keyEffectiveInputLimit   = "effectiveInputLimit"
	keyEffectiveReserveLimit = "effectiveReserveLimit"
	keyVisibilityDogfood     = "visibility"
	keyNativePrompt          = "nativePrompt"
	keyNativeTools           = "nativeTools"
	keyNativeHistory         = "nativeHistory"
	keySectionLabel          = "label"
	keyAllocatorSection      = "allocatorSection"
	keyAllocatedTokens       = "allocatedTokens"
	keyActualTokens          = "actualTokens"
	keySelectedSourceIDs     = "selectedSourceIds"
	keySelectedScores        = "selectedScores"
	keyUnavailableReason     = "unavailableReason"
	keyOmittedIDs            = "omittedIds"
	keyTruncated             = "truncated"
	keyInputSchema           = "inputSchema"
	keyOutputSchema          = "outputSchema"
	keySchemaDigest          = "schemaDigest"

	// Patterns and fixed values.
	dogfoodStepIDPattern = `^[A-Za-z0-9_-]{1,256}$`
	sha256CharLength     = 64
	visibilityLiteral    = "exaix_submission_only"
	unknownNativeLiteral = "unknown"
)

// ContextRecordSurface names which dogfood launch path produced a capture record.
type ContextRecordSurface string

// ContextRecordSurface values are the closed set of capture surfaces.
const (
	ContextRecordSurfaceCLIDelegate          ContextRecordSurface = "cli_delegate"
	ContextRecordSurfaceSessionDelegateCycle ContextRecordSurface = "session_delegate_cycle"
)

// ParseContextRecordSurface validates a ContextRecordSurface string.
func ParseContextRecordSurface(raw string) (ContextRecordSurface, error) {
	return parseLocalEnum(
		"context record surface", raw, ContextRecordSurfaceCLIDelegate, ContextRecordSurfaceSessionDelegateCycle,
	)
}

// ContextRecordTokenSource tells whether a token count was counted or heuristic.
type ContextRecordTokenSource string

// ContextRecordTokenSource values are the closed set of token count sources.
const (
	ContextRecordTokenSourceCounted   ContextRecordTokenSource = "counted"
	ContextRecordTokenSourceHeuristic ContextRecordTokenSource = "heuristic"
)

// ParseContextRecordTokenSource validates a ContextRecordTokenSource string.
func ParseContextRecordTokenSource(raw string) (ContextRecordTokenSource, error) {
	return parseLocalEnum(
		"context record token source", raw, ContextRecordTokenSourceCounted, ContextRecordTokenSourceHeuristic,
	)
}

// ContextRecordSection holds budget and selection evidence for one prompt section.
type ContextRecordSection struct {
	Label             string
	AllocatorSection  string
	AllocatedTokens   int
	ActualTokens      int
	SelectedSourceIDs []string
	SelectedScores    []float64
	UnavailableReason Field[string]
	OmittedIDs        []string
	Truncated         bool
}

// ContextRecordTool holds one MCP tool definition granted to a dogfood child launch.
type ContextRecordTool struct {
	Name         string
	Description  string
	InputSchema  map[string]Value
	OutputSchema map[string]Value
	SchemaDigest string
}

// ContextRecordSummary is the listing view of one dogfood context capture record.
type ContextRecordSummary struct {
	RecordID         string
	ExecutionTraceID string
	ParentTraceID    string
	StepID           string
	Sequence         int
	Turn             int
	Attempt          int
	Surface          ContextRecordSurface
	Model            string
	Timestamp        string
}

// ContextRecord is the immutable capture record of a bounded dogfood child prompt submission.
type ContextRecord struct {
	SchemaVersion int
	ContextRecordSummary
	OriginalInputSha256   string
	PromptText            string
	PromptSha256          string
	OriginalTokenCount    int
	FinalTokenCount       int
	TokenSource           ContextRecordTokenSource
	EffectiveInputLimit   int
	EffectiveReserveLimit int
	Sections              []ContextRecordSection
	Tools                 []ContextRecordTool
	Visibility            string
	NativePrompt          string
	NativeTools           string
	NativeHistory         string
}

func registerDogfoodContextDecoders(registry map[string]Decoder) {
	registry["dogfood_context.ContextRecordSchema"] = structuredDecoder(decodeContextRecordValue)
	registry["dogfood_context.ContextRecordSummarySchema"] = structuredDecoder(decodeContextRecordSummaryValue)
}

func contextRecordSummaryKeys() []string {
	return []string{
		keyRecordIDCamel, keyExecutionTraceID, keyParentTraceID, keyStepIDCamel,
		keySequence, keyTurn, keyAttempt, keySurface, keyModel, keyTimestampCamel,
	}
}

func contextRecordKeys() []string {
	return append(
		append([]string{keySchemaVersion2}, contextRecordSummaryKeys()...),
		keyOriginalInputSha256, keyPromptText, keyPromptSha256,
		keyOriginalTokenCount, keyFinalTokenCount, keyTokenSource,
		keyEffectiveInputLimit, keyEffectiveReserveLimit, keySections, keyTools,
		keyVisibilityDogfood, keyNativePrompt, keyNativeTools, keyNativeHistory,
	)
}

func decodeContextRecordSummaryFields(
	kept map[string]Value,
	base Path,
	issues []Issue,
) (ContextRecordSummary, []Issue) {
	var out ContextRecordSummary
	out.RecordID, issues = requireUUID(kept, keyRecordIDCamel, base, issues)
	out.ExecutionTraceID, issues = requireUUID(kept, keyExecutionTraceID, base, issues)
	out.ParentTraceID, issues = requireUUID(kept, keyParentTraceID, base, issues)
	out.StepID, issues = requirePatternString(kept, keyStepIDCamel, dogfoodStepIDPattern, base, issues)
	out.Sequence, issues = requireIntBounded(kept, keySequence, minInt(1), base, issues)
	out.Turn, issues = requireIntBounded(kept, keyTurn, minInt(0), base, issues)
	out.Attempt, issues = requireIntBounded(kept, keyAttempt, minInt(1), base, issues)
	out.Surface, issues = requireEnum(kept, keySurface, ParseContextRecordSurface, base, issues)
	out.Model, issues = requireBounded(kept, keyModel, 1, 0, base, issues)
	out.Timestamp, issues = requireDateTime(kept, keyTimestampCamel, base, issues)
	return out, issues
}

func decodeContextRecordSummaryValue(val Value, base Path) (ContextRecordSummary, error) {
	kept, issues := decodeObjectKeys(val, contextRecordSummaryKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ContextRecordSummary{}, &ValidationError{Issues: issues}
	}
	out, issues := decodeContextRecordSummaryFields(kept, base, issues)
	if len(issues) > 0 {
		return ContextRecordSummary{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeContextRecordValue(val Value, base Path) (ContextRecord, error) {
	kept, issues := decodeObjectKeys(val, contextRecordKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ContextRecord{}, &ValidationError{Issues: issues}
	}
	var out ContextRecord
	out.SchemaVersion, issues = requireSchemaVersion(kept, keySchemaVersion2, base, issues)
	out.ContextRecordSummary, issues = decodeContextRecordSummaryFields(kept, base, issues)
	out.OriginalInputSha256, issues = requireBounded(
		kept, keyOriginalInputSha256, sha256CharLength, sha256CharLength, base, issues,
	)
	out.PromptText, issues = requireString(kept, keyPromptText, base, issues)
	out.PromptSha256, issues = requireBounded(
		kept, keyPromptSha256, sha256CharLength, sha256CharLength, base, issues,
	)
	out, issues = decodeContextRecordMetrics(kept, out, base, issues)
	out, issues = decodeContextRecordVisibility(kept, out, base, issues)
	if len(issues) > 0 {
		return ContextRecord{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeContextRecordMetrics(
	kept map[string]Value,
	out ContextRecord,
	base Path,
	issues []Issue,
) (ContextRecord, []Issue) {
	out.OriginalTokenCount, issues = requireIntBounded(kept, keyOriginalTokenCount, minInt(0), base, issues)
	out.FinalTokenCount, issues = requireIntBounded(kept, keyFinalTokenCount, minInt(0), base, issues)
	out.TokenSource, issues = requireEnum(kept, keyTokenSource, ParseContextRecordTokenSource, base, issues)
	out.EffectiveInputLimit, issues = requireIntBounded(kept, keyEffectiveInputLimit, minInt(1), base, issues)
	out.EffectiveReserveLimit, issues = requireIntBounded(kept, keyEffectiveReserveLimit, minInt(0), base, issues)
	out.Sections, issues = decodeRequiredList(kept, keySections, base, decodeContextRecordSectionValue, issues)
	out.Tools, issues = decodeRequiredList(kept, keyTools, base, decodeContextRecordToolValue, issues)
	return out, issues
}

func decodeContextRecordVisibility(
	kept map[string]Value,
	out ContextRecord,
	base Path,
	issues []Issue,
) (ContextRecord, []Issue) {
	out.Visibility, issues = requireEnum(
		kept, keyVisibilityDogfood, oneOf("visibility", visibilityLiteral), base, issues,
	)
	out.NativePrompt, issues = requireEnum(
		kept, keyNativePrompt, oneOf("nativePrompt", unknownNativeLiteral), base, issues,
	)
	out.NativeTools, issues = requireEnum(
		kept, keyNativeTools, oneOf("nativeTools", unknownNativeLiteral), base, issues,
	)
	out.NativeHistory, issues = requireEnum(
		kept, keyNativeHistory, oneOf("nativeHistory", unknownNativeLiteral), base, issues,
	)
	return out, issues
}

func decodeContextRecordSectionValue(val Value, base Path) (ContextRecordSection, error) {
	known := []string{
		keySectionLabel, keyAllocatorSection, keyAllocatedTokens, keyActualTokens,
		keySelectedSourceIDs, keySelectedScores, keyUnavailableReason, keyOmittedIDs, keyTruncated,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ContextRecordSection{}, &ValidationError{Issues: issues}
	}
	var out ContextRecordSection
	out.Label, issues = requireBounded(kept, keySectionLabel, 1, 0, base, issues)
	out.AllocatorSection, issues = requireBounded(kept, keyAllocatorSection, 1, 0, base, issues)
	out.AllocatedTokens, issues = requireIntBounded(kept, keyAllocatedTokens, minInt(0), base, issues)
	out.ActualTokens, issues = requireIntBounded(kept, keyActualTokens, minInt(0), base, issues)
	out.SelectedSourceIDs, issues = requireStringSlice(kept, keySelectedSourceIDs, base, issues)
	out.SelectedScores, issues = decodeRequiredList(kept, keySelectedScores, base, decodeFloatValue, issues)
	out.UnavailableReason, issues = optionalStringField(kept, keyUnavailableReason, base, issues)
	out.OmittedIDs, issues = requireStringSlice(kept, keyOmittedIDs, base, issues)
	out.Truncated, issues = requireBool(kept, keyTruncated, base, issues)
	if len(issues) > 0 {
		return ContextRecordSection{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeContextRecordToolValue(val Value, base Path) (ContextRecordTool, error) {
	known := []string{keyName, keyDescription, keyInputSchema, keyOutputSchema, keySchemaDigest}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ContextRecordTool{}, &ValidationError{Issues: issues}
	}
	var out ContextRecordTool
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	out.InputSchema, issues = requireObjectMap(kept, keyInputSchema, base, issues)
	out.OutputSchema, issues = requireObjectMap(kept, keyOutputSchema, base, issues)
	out.SchemaDigest, issues = requireBounded(kept, keySchemaDigest, 1, 0, base, issues)
	if len(issues) > 0 {
		return ContextRecordTool{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFloatValue(val Value, base Path) (float64, error) {
	n, issues := parseNumber(val, base)
	if len(issues) > 0 {
		return 0, &ValidationError{Issues: issues}
	}
	return n, nil
}

func requireObjectMap(
	kept map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string]Value, []Issue) {
	v, ok := kept[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	return v.Fields, issues
}
