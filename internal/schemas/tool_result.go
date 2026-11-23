package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyCode             = "code"
	keySuccess          = "success"
	keyError            = "error"
	keyMeta             = "meta"
	keyResultType       = "resultType"
	keySchemaVersion2   = "schemaVersion"
	keyRetryable        = "retryable"
	keyStage            = "stage"
	keyRetryAllowed     = "retryAllowed"
	keySideEffectRisk   = "sideEffectRisk"
	keyToolErrorCode    = "toolErrorCode"
	keyRawResult        = "rawResult"
	keyReqIdempotency   = "requiresIdempotency"
	keyAllowRetryAfter  = "allowRetryAfterSideEffect"
	keyLogFailures      = "logValidationFailures"
	keyTriggerAmendment = "triggerPlanAmendmentOnFailure"
	keyEnvelopeSchema   = "envelopeSchema"
	keyResultDataSchema = "resultDataSchema"
	keyRemediation      = "remediationPolicy"
	keyExperimental     = "experimental"

	// Other.
	// Tool results.
	maxToolResultRetries = 20
)

// ToolResultEnvelopeMeta describes the tool and schema version of a result.
type ToolResultEnvelopeMeta struct {
	Tool          string
	ResultType    string
	SchemaVersion string
	Retryable     Field[bool]
}

// ToolResultEnvelope is the common wrapper of a tool result.
type ToolResultEnvelope struct {
	Success bool
	Data    Field[Value]
	Error   Field[string]
	Meta    Field[ToolResultEnvelopeMeta]
}

// ToolResultIssue is one validation problem of a tool result.
type ToolResultIssue struct {
	Path    []string
	Message string
	Code    string
}

// ToolResultValidationFailure records why a tool result failed validation.
type ToolResultValidationFailure struct {
	Tool           string
	Stage          string
	Severity       leaf.Severity
	RetryAllowed   bool
	SideEffectRisk leaf.ToolSideEffectScope
	ToolErrorCode  Field[leaf.ToolErrorCode]
	Issues         []ToolResultIssue
	RawResult      Field[Value]
}

// ToolResultRemediationPolicy tells how the runtime reacts to an invalid tool result.
type ToolResultRemediationPolicy struct {
	Tool                          string
	Mode                          string
	MaxRetries                    int
	RequiresIdempotency           bool
	AllowRetryAfterSideEffect     bool
	LogValidationFailures         bool
	TriggerPlanAmendmentOnFailure bool
}

// ToolResultSchemaDescriptor describes the schema and remediation of one tool result.
type ToolResultSchemaDescriptor struct {
	Tool              string
	SchemaVersion     string
	EnvelopeSchema    Field[Value]
	ResultDataSchema  Field[Value]
	RemediationPolicy ToolResultRemediationPolicy
	Experimental      bool
}

// ToolResultSchemaRequest asks for the schema of one tool result.
type ToolResultSchemaRequest struct {
	Tool string
}

func validationStages() []string {
	return []string{"executor_boundary", "registry_boundary", "adapter_boundary", "mcp_boundary"}
}

func remediationModes() []string {
	return []string{"fail_closed", "normalize_then_validate", "retry_once", "retry_with_backoff", "escalate_only"}
}

func registerToolResultDecoders(registry map[string]Decoder) {
	registry["tool_result.ToolResultEnvelopeSchema"] = structuredDecoder(decodeToolResultEnvelopeValue)
	registry["tool_result.ToolResultValidationFailureSchema"] = structuredDecoder(decodeToolResultFailureValue)
	registry["tool_result.ToolResultRemediationPolicySchema"] = structuredDecoder(decodeRemediationPolicyValue)
	registry["tool_result.ToolResultSchemaDescriptorSchema"] = structuredDecoder(decodeSchemaDescriptorValue)
	registry["tool_result.ToolResultSchemaRequestSchema"] = structuredDecoder(decodeSchemaRequestValue)
}

func decodeEnvelopeMetaValue(val Value, base Path) (ToolResultEnvelopeMeta, error) {
	known := []string{keyTool, keyResultType, keySchemaVersion2, keyRetryable}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultEnvelopeMeta{}, &ValidationError{Issues: issues}
	}
	var out ToolResultEnvelopeMeta
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	out.ResultType, issues = requireBounded(kept, keyResultType, 1, 0, base, issues)
	out.SchemaVersion, issues = requireBounded(kept, keySchemaVersion2, 1, 0, base, issues)
	out.Retryable, issues = optionalBoolField(kept, keyRetryable, base, issues)
	if len(issues) > 0 {
		return ToolResultEnvelopeMeta{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeToolResultEnvelopeValue(val Value, base Path) (ToolResultEnvelope, error) {
	known := []string{keySuccess, keyData, keyError, keyMeta}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultEnvelope{}, &ValidationError{Issues: issues}
	}
	var out ToolResultEnvelope
	out.Success, issues = requireBool(kept, keySuccess, base, issues)
	if dv, ok := kept[keyData]; ok {
		out.Data = Set(dv)
	}
	out.Error, issues = optionalStringField(kept, keyError, base, issues)
	out.Meta, issues = optionalDecoded(kept, keyMeta, base, decodeEnvelopeMetaValue, issues)
	if len(issues) == 0 {
		issues = append(issues, validateEnvelopeError(out, base)...)
	}
	if len(issues) > 0 {
		return ToolResultEnvelope{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func validateEnvelopeError(env ToolResultEnvelope, base Path) []Issue {
	path := base.Append(KeySeg(keyError))
	switch {
	case env.Success && env.Error.IsSet():
		return []Issue{
			{Path: path, Code: IssueCustom, Message: "Successful tool results must not include an error message"},
		}
	case !env.Success && !env.Error.IsSet():
		return []Issue{{Path: path, Code: IssueCustom, Message: "Failed tool results must include an error message"}}
	}
	return nil
}

func decodeToolResultIssueValue(val Value, base Path) (ToolResultIssue, error) {
	kept, issues := decodeObjectKeys(val, []string{keyPath, keyMessage, keyCode}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultIssue{}, &ValidationError{Issues: issues}
	}
	var out ToolResultIssue
	out.Path, issues = requireStringSlice(kept, keyPath, base, issues)
	out.Message, issues = requireString(kept, keyMessage, base, issues)
	out.Code, issues = requireString(kept, keyCode, base, issues)
	if len(issues) > 0 {
		return ToolResultIssue{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func parseValidationStage(raw string) (string, error) {
	return parseLocalEnum("validation stage", raw, validationStages()...)
}

func parseRemediationMode(raw string) (string, error) {
	return parseLocalEnum("remediation mode", raw, remediationModes()...)
}

func decodeToolResultFailureValue(val Value, base Path) (ToolResultValidationFailure, error) {
	known := []string{
		keyTool, keyStage, keySeverity, keyRetryAllowed, keySideEffectRisk, keyToolErrorCode, keyIssues, keyRawResult,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultValidationFailure{}, &ValidationError{Issues: issues}
	}
	var out ToolResultValidationFailure
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	out.Stage, issues = requireEnum(kept, keyStage, parseValidationStage, base, issues)
	out.Severity, issues = requireEnum(kept, keySeverity, leaf.ParseSeverity, base, issues)
	out.RetryAllowed, issues = requireBool(kept, keyRetryAllowed, base, issues)
	out.SideEffectRisk, issues = requireEnum(kept, keySideEffectRisk, leaf.ParseToolSideEffectScope, base, issues)
	out.ToolErrorCode, issues = optionalEnumField(kept, keyToolErrorCode, leaf.ParseToolErrorCode, base, issues)
	out.Issues, issues = decodeRequiredList(kept, keyIssues, base, decodeToolResultIssueValue, issues)
	if rv, ok := kept[keyRawResult]; ok {
		out.RawResult = Set(rv)
	}
	if len(issues) > 0 {
		return ToolResultValidationFailure{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRemediationPolicyValue(val Value, base Path) (ToolResultRemediationPolicy, error) {
	known := []string{
		keyTool, keyMode2, keyMaxRetries, keyReqIdempotency, keyAllowRetryAfter, keyLogFailures, keyTriggerAmendment,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultRemediationPolicy{}, &ValidationError{Issues: issues}
	}
	var out ToolResultRemediationPolicy
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	out.Mode, issues = requireEnum(kept, keyMode2, parseRemediationMode, base, issues)
	out.MaxRetries, issues = optionalIntDefault(kept, keyMaxRetries, 0, rangeInt(0, maxToolResultRetries), base, issues)
	out.RequiresIdempotency, issues = boolDefault(kept, keyReqIdempotency, true, base, issues)
	out.AllowRetryAfterSideEffect, issues = boolDefault(kept, keyAllowRetryAfter, false, base, issues)
	out.LogValidationFailures, issues = boolDefault(kept, keyLogFailures, true, base, issues)
	out.TriggerPlanAmendmentOnFailure, issues = boolDefault(kept, keyTriggerAmendment, false, base, issues)
	if len(issues) > 0 {
		return ToolResultRemediationPolicy{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSchemaDescriptorValue(val Value, base Path) (ToolResultSchemaDescriptor, error) {
	known := []string{
		keyTool, keySchemaVersion2, keyEnvelopeSchema, keyResultDataSchema, keyRemediation, keyExperimental,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultSchemaDescriptor{}, &ValidationError{Issues: issues}
	}
	var out ToolResultSchemaDescriptor
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	out.SchemaVersion, issues = requireBounded(kept, keySchemaVersion2, 1, 0, base, issues)
	if ev, ok := kept[keyEnvelopeSchema]; ok {
		out.EnvelopeSchema = Set(ev)
	}
	if rv, ok := kept[keyResultDataSchema]; ok {
		out.ResultDataSchema = Set(rv)
	}
	out.RemediationPolicy, issues = decodeRequiredObject(
		kept, keyRemediation, base, decodeRemediationPolicyValue, issues,
	)
	out.Experimental, issues = boolDefault(kept, keyExperimental, true, base, issues)
	if len(issues) > 0 {
		return ToolResultSchemaDescriptor{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSchemaRequestValue(val Value, base Path) (ToolResultSchemaRequest, error) {
	kept, issues := decodeObjectKeys(val, []string{keyTool}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolResultSchemaRequest{}, &ValidationError{Issues: issues}
	}
	var out ToolResultSchemaRequest
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	if len(issues) > 0 {
		return ToolResultSchemaRequest{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
