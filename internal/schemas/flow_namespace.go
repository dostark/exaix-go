package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEnabled2     = "enabled"
	keyMaxBytes     = "maxBytes"
	keyReads        = "reads"
	keyWrites       = "writes"
	keyKey          = "key"
	keyValue        = "value"
	keyAuthorStepID = "authorStepId"
	keyUpdatedAtNS  = "updatedAt"
	keyGroup        = "group"
	keyOrder        = "order"
	keyTimeoutMsNS  = "timeout_ms"
	keyContinueOnEr = "continue_on_error"

	// Other.
	// Namespace.
	defaultNamespaceMaxBytes = 65536
)

// ParallelMergeMode tells how a parallel group merges its results.
type ParallelMergeMode string

// ParallelMergeMode values are the closed set of merge modes.
const (
	ParallelMergeAll     ParallelMergeMode = "all"
	ParallelMergeOrdered ParallelMergeMode = "ordered"
	ParallelMergeConcat  ParallelMergeMode = "concat"
	ParallelMergeManual  ParallelMergeMode = "manual"
)

// ParseParallelMergeMode validates a ParallelMergeMode string.
func ParseParallelMergeMode(raw string) (ParallelMergeMode, error) {
	return parseLocalEnum("parallel merge mode", raw,
		ParallelMergeAll, ParallelMergeOrdered, ParallelMergeConcat, ParallelMergeManual,
	)
}

// NamespaceWriteMode tells whether a step write replaces or extends a namespace key.
type NamespaceWriteMode string

// NamespaceWriteMode values are the closed set of write modes.
const (
	NamespaceWriteReplace NamespaceWriteMode = "write"
	NamespaceWriteAppend  NamespaceWriteMode = "append"
)

// ParseNamespaceWriteMode validates a NamespaceWriteMode string.
func ParseNamespaceWriteMode(raw string) (NamespaceWriteMode, error) {
	return parseLocalEnum("namespace write mode", raw, NamespaceWriteReplace, NamespaceWriteAppend)
}

// FlowNamespaceConfig turns on the shared namespace of a flow.
type FlowNamespaceConfig struct {
	Enabled  bool
	Format   leaf.FlowOutputFormat
	MaxBytes int
}

// FlowNamespaceRead names a namespace key that a step reads.
type FlowNamespaceRead struct {
	Key      string
	Required bool
}

// FlowNamespaceWrite names a namespace key that a step sets.
type FlowNamespaceWrite struct {
	Key  string
	From Field[string]
	Mode NamespaceWriteMode
}

// FlowStepNamespace lists the namespace keys that one step reads and writes.
type FlowStepNamespace struct {
	Reads  []FlowNamespaceRead
	Writes []FlowNamespaceWrite
}

// FlowNamespaceEntry is one stored namespace value.
type FlowNamespaceEntry struct {
	Key          string
	Value        string
	AuthorStepID string
	UpdatedAt    string
}

// FlowParallelConfig puts a step in a parallel group.
type FlowParallelConfig struct {
	Group           string
	MergeMode       ParallelMergeMode
	Order           Field[[]string]
	TimeoutMs       Field[float64]
	ContinueOnError Field[bool]
}

func registerFlowNamespaceDecoders(registry map[string]Decoder) {
	registry["flow.ZFlowNamespaceConfig"] = yamlStructuredDecoder(decodeFlowNamespaceConfigValue)
	registry["flow.ZFlowNamespaceRead"] = yamlStructuredDecoder(decodeFlowNamespaceReadValue)
	registry["flow.ZFlowNamespaceWrite"] = yamlStructuredDecoder(decodeFlowNamespaceWriteValue)
	registry["flow.ZFlowStepNamespace"] = yamlStructuredDecoder(decodeFlowStepNamespaceValue)
	registry["flow.ZFlowNamespaceEntry"] = yamlStructuredDecoder(decodeFlowNamespaceEntryValue)
	registry["flow.ZParallelMergeMode"] = stringEnumDecoder(ParseParallelMergeMode)
	registry["flow.ZFlowParallelConfig"] = yamlStructuredDecoder(decodeFlowParallelConfigValue)
}

func parseNamespaceFormat(raw string) (leaf.FlowOutputFormat, error) {
	return parseLocalEnum(
		"namespace format", raw, leaf.FlowOutputFormatMarkdown, leaf.FlowOutputFormat(leaf.DataFormatYAML),
	)
}

func decodeFlowNamespaceConfigValue(val Value, base Path) (FlowNamespaceConfig, error) {
	kept, issues := decodeObjectKeys(val, []string{keyEnabled, keyFormat, keyMaxBytes}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowNamespaceConfig{}, &ValidationError{Issues: issues}
	}
	var out FlowNamespaceConfig
	enabled, next := optionalBoolField(kept, keyEnabled, base, issues)
	issues = next
	out.Enabled = ApplyDefault(enabled, false)
	out.Format, issues = optionalEnumDefault(
		kept, keyFormat, leaf.FlowOutputFormatMarkdown, parseNamespaceFormat, base, issues,
	)
	out.MaxBytes, issues = optionalIntDefault(kept, keyMaxBytes, defaultNamespaceMaxBytes, minInt(1), base, issues)
	if len(issues) > 0 {
		return FlowNamespaceConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowNamespaceReadValue(val Value, base Path) (FlowNamespaceRead, error) {
	kept, issues := decodeObjectKeys(val, []string{keyKey, keyRequired}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowNamespaceRead{}, &ValidationError{Issues: issues}
	}
	var out FlowNamespaceRead
	out.Key, issues = requireBounded(kept, keyKey, 1, 0, base, issues)
	required, next := optionalBoolField(kept, keyRequired, base, issues)
	issues = next
	out.Required = ApplyDefault(required, false)
	if len(issues) > 0 {
		return FlowNamespaceRead{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowNamespaceWriteValue(val Value, base Path) (FlowNamespaceWrite, error) {
	kept, issues := decodeObjectKeys(val, []string{keyKey, keyFrom, keyMode}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowNamespaceWrite{}, &ValidationError{Issues: issues}
	}
	var out FlowNamespaceWrite
	out.Key, issues = requireBounded(kept, keyKey, 1, 0, base, issues)
	out.From, issues = optionalBounded(kept, keyFrom, 1, 0, base, issues)
	out.Mode, issues = optionalEnumDefault(kept, keyMode, NamespaceWriteReplace, ParseNamespaceWriteMode, base, issues)
	if len(issues) > 0 {
		return FlowNamespaceWrite{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowStepNamespaceValue(val Value, base Path) (FlowStepNamespace, error) {
	kept, issues := decodeObjectKeys(val, []string{keyReads, keyWrites}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowStepNamespace{}, &ValidationError{Issues: issues}
	}
	out := FlowStepNamespace{Reads: []FlowNamespaceRead{}, Writes: []FlowNamespaceWrite{}}
	if rv, ok := kept[keyReads]; ok {
		out.Reads, issues = decodeList(rv, base.Append(KeySeg(keyReads)), decodeFlowNamespaceReadValue, issues)
	}
	if wv, ok := kept[keyWrites]; ok {
		out.Writes, issues = decodeList(wv, base.Append(KeySeg(keyWrites)), decodeFlowNamespaceWriteValue, issues)
	}
	if len(issues) > 0 {
		return FlowStepNamespace{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowNamespaceEntryValue(val Value, base Path) (FlowNamespaceEntry, error) {
	known := []string{keyKey, keyValue, keyAuthorStepID, keyUpdatedAtNS}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowNamespaceEntry{}, &ValidationError{Issues: issues}
	}
	var out FlowNamespaceEntry
	out.Key, issues = requireString(kept, keyKey, base, issues)
	out.Value, issues = requireString(kept, keyValue, base, issues)
	out.AuthorStepID, issues = requireString(kept, keyAuthorStepID, base, issues)
	out.UpdatedAt, issues = requireDateTime(kept, keyUpdatedAtNS, base, issues)
	if len(issues) > 0 {
		return FlowNamespaceEntry{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowParallelConfigValue(val Value, base Path) (FlowParallelConfig, error) {
	known := []string{keyGroup, keyMergeMode, keyOrder, keyTimeoutMsNS, keyContinueOnEr}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowParallelConfig{}, &ValidationError{Issues: issues}
	}
	var out FlowParallelConfig
	out.Group, issues = requireBounded(kept, keyGroup, 1, 0, base, issues)
	out.MergeMode, issues = optionalEnumDefault(
		kept, keyMergeMode, ParallelMergeAll, ParseParallelMergeMode, base, issues,
	)
	out.Order, issues = optionalStringList(kept, keyOrder, base, issues)
	out.TimeoutMs, issues = optionalFloatField(kept, keyTimeoutMsNS, posFloat(), base, issues)
	out.ContinueOnError, issues = optionalBoolField(kept, keyContinueOnEr, base, issues)
	if len(issues) > 0 {
		return FlowParallelConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
