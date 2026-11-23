package schemas

import (
	"strings"
	"testing"
)

func TestToolResultEnvelopeRules(t *testing.T) {
	t.Parallel()
	const schema = "tool_result.ToolResultEnvelopeSchema"

	for _, ok := range []string{
		`{"success":true}`,
		`{"success":true,"data":{"a":[1,null,"x"]},"meta":{"tool":"t","resultType":"r","schemaVersion":"1",` +
			`"retryable":false}}`,
		`{"success":false,"error":"boom"}`,
	} {
		if _, err := decodeAs[ToolResultEnvelope](t, schema, ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	assertRejected(t, schema, `{"success":true,"error":"x"}`, "must not include an error message")
	assertRejected(t, schema, `{"success":false}`, "must include an error message")
	assertRejected(t, schema, `{}`, "success")
	assertRejected(t, schema, `{"success":true,"meta":{"tool":"","resultType":"r","schemaVersion":"1"}}`, "meta.tool")
	assertRejected(t, schema, `{"success":true,"meta":{"tool":"t","resultType":"r"}}`, "meta.schemaVersion")
}

func TestToolResultValidationFailureRules(t *testing.T) {
	t.Parallel()
	const schema = "tool_result.ToolResultValidationFailureSchema"

	valid := `{"tool":"t","stage":"mcp_boundary","severity":"error","retryAllowed":false,"sideEffectRisk":"none",` +
		`"issues":[{"path":["a","b"],"message":"m","code":"c"}]}`
	if _, err := decodeAs[ToolResultValidationFailure](t, schema, valid); err != nil {
		t.Fatalf("valid: %v", err)
	}
	assertRejected(t, schema, strings.Replace(valid, `"mcp_boundary"`, `"somewhere"`, 1), "stage")
	assertRejected(t, schema, strings.Replace(valid, `"error"`, `"fatal"`, 1), "severity")
	assertRejected(t, schema, strings.Replace(valid, `"path":["a","b"]`, `"path":[1]`, 1), "issues[0].path[0]")
	assertRejected(
		t,
		schema,
		strings.Replace(valid, `"issues":[{"path":["a","b"],"message":"m","code":"c"}]`, `"issues":[{}]`, 1),
		"issues[0].path",
	)
	assertRejected(t, schema, strings.Replace(valid, `"retryAllowed":false`, `"retryAllowed":"no"`, 1), "retryAllowed")
}

func TestToolResultRemediationPolicyRules(t *testing.T) {
	t.Parallel()
	const schema = "tool_result.ToolResultRemediationPolicySchema"

	got, err := decodeAs[ToolResultRemediationPolicy](t, schema, `{"tool":"t","mode":"fail_closed"}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.MaxRetries != 0 || !got.RequiresIdempotency || got.AllowRetryAfterSideEffect ||
		!got.LogValidationFailures || got.TriggerPlanAmendmentOnFailure {
		t.Errorf("defaults = %+v", got)
	}
	assertRejected(t, schema, `{"tool":"t","mode":"retry_forever"}`, "mode")
	assertRejected(t, schema, `{"tool":"t","mode":"retry_once","maxRetries":21}`, "maxRetries")
	assertRejected(t, schema, `{"tool":"t","mode":"retry_once","maxRetries":-1}`, "maxRetries")
	assertRejected(t, schema, `{"tool":"","mode":"retry_once"}`, "tool")
}

func TestToolResultSchemaDescriptorAndRequest(t *testing.T) {
	t.Parallel()

	const descriptor = "tool_result.ToolResultSchemaDescriptorSchema"
	valid := `{"tool":"t","schemaVersion":"1","envelopeSchema":{"type":"object"},` +
		`"remediationPolicy":{"tool":"t","mode":"escalate_only"}}`
	got, err := decodeAs[ToolResultSchemaDescriptor](t, descriptor, valid)
	if err != nil || !got.Experimental {
		t.Fatalf("descriptor: %v %+v", err, got)
	}
	assertRejected(
		t,
		descriptor,
		strings.Replace(valid, `"remediationPolicy":{"tool":"t","mode":"escalate_only"}`, `"x":1`, 1),
		"remediationPolicy",
	)
	assertRejected(
		t, descriptor, strings.Replace(valid, `"schemaVersion":"1"`, `"schemaVersion":""`, 1), "schemaVersion",
	)
	const request = "tool_result.ToolResultSchemaRequestSchema"
	if _, err := decodeAs[ToolResultSchemaRequest](t, request, `{"tool":"run_command"}`); err != nil {
		t.Errorf("request: %v", err)
	}
	assertRejected(t, "tool_result.ToolResultSchemaRequestSchema", `{"tool":""}`, "tool")
}
