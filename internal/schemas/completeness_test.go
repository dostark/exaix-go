package schemas

import (
	"reflect"
	"strings"
	"testing"
)

func TestAciDocSchemaRules(t *testing.T) {
	t.Parallel()
	const schema = "aci_doc.AciDocSchema"

	valid := `{"summary":"Read a single file safely.",` +
		`"when_to_use":"Use when inspecting a known source file.",` +
		`"when_not_to_use":"Do not use for directory listings.",` +
		`"example":{"input":{"path":"README.md"},"output":"file body",` +
		`"rationale":"Shows a minimal valid read call."},` +
		`"anti_example":{"input":{"path":"/etc/passwd"},` +
		`"why_wrong":"Outside the workspace root."},"extra":"stripped"}`
	got, err := decodeAs[AciDoc](t, schema, valid)
	want := AciDoc{
		Summary: "Read a single file safely.", WhenToUse: "Use when inspecting a known source file.",
		WhenNotUse: "Do not use for directory listings.",
		Example: AciDocExample{
			Input:  map[string]Value{"path": {Kind: KindString, Text: "README.md"}},
			Output: "file body", Rationale: "Shows a minimal valid read call.",
		},
		AntiExample: AciDocAntiExample{
			Input:    map[string]Value{"path": {Kind: KindString, Text: "/etc/passwd"}},
			WhyWrong: "Outside the workspace root.",
		},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ACI doc = %+v, want %+v, error %v", got, want, err)
	}
	assertRejected(t, schema, strings.Replace(valid, `"Read a single file safely."`, `"short"`, 1), "summary")
	assertRejected(t, schema, strings.Replace(valid, `"file body"`, `""`, 1), "example.output")

	tooMany := make([]string, 0, 17)
	for i := range 17 {
		tooMany = append(tooMany, `"k`+itoa(i)+`":1`)
	}
	manyDoc := strings.Replace(valid, `{"path":"README.md"}`, `{`+strings.Join(tooMany, ",")+`}`, 1)
	assertRejected(t, schema, manyDoc, "example.input")

	oversized := `{"payload":"` + strings.Repeat("a", 1001) + `"}`
	bigDoc := strings.Replace(valid, `{"path":"/etc/passwd"}`, oversized, 1)
	assertRejected(t, schema, bigDoc, "anti_example.input")
}

func TestDogfoodContextSchemas(t *testing.T) {
	t.Parallel()
	const (
		recSchema = "dogfood_context.ContextRecordSchema"
		sumSchema = "dogfood_context.ContextRecordSummarySchema"
		u1        = "123e4567-e89b-42d3-a456-426614174000"
		u2        = "123e4567-e89b-42d3-a456-426614174001"
		u3        = "123e4567-e89b-42d3-a456-426614174002"
	)

	summary := `{"recordId":"` + u1 + `","executionTraceId":"` + u2 + `","parentTraceId":"` + u3 + `",` +
		`"stepId":"step_1","sequence":1,"turn":0,"attempt":1,"surface":"cli_delegate",` +
		`"model":"claude-sonnet","timestamp":"2026-01-01T00:00:00Z"}`
	gotSum, err := decodeAs[ContextRecordSummary](t, sumSchema, summary)
	wantSummary := ContextRecordSummary{
		RecordID: u1, ExecutionTraceID: u2, ParentTraceID: u3, StepID: "step_1",
		Sequence: 1, Turn: 0, Attempt: 1, Surface: "cli_delegate",
		Model: "claude-sonnet", Timestamp: "2026-01-01T00:00:00Z",
	}
	if err != nil || gotSum != wantSummary {
		t.Fatalf("summary = %+v, want %+v, error %v", gotSum, wantSummary, err)
	}
	assertRejected(t, sumSchema, strings.Replace(summary, `"step_1"`, `"bad step"`, 1), "stepId")
	assertRejected(t, sumSchema, strings.Replace(summary, `"sequence":1`, `"sequence":0`, 1), "sequence")
	assertRejected(t, sumSchema, strings.Replace(summary, `"model"`, `"extra":1,"model"`, 1), "unrecognized")

	rec := `{"schemaVersion":1,"recordId":"` + u1 + `","executionTraceId":"` + u2 + `","parentTraceId":"` + u3 + `",` +
		`"stepId":"step-1","sequence":1,"turn":0,"attempt":1,"surface":"session_delegate_cycle",` +
		`"model":"claude-sonnet","timestamp":"2026-01-01T00:00:00Z",` +
		`"originalInputSha256":"` + specDigest + `","promptText":"hello","promptSha256":"` + specDigest + `",` +
		`"originalTokenCount":10,"finalTokenCount":8,"tokenSource":"counted",` +
		`"effectiveInputLimit":1000,"effectiveReserveLimit":100,` +
		`"sections":[{"label":"sys","allocatorSection":"system","allocatedTokens":100,"actualTokens":8,` +
		`"selectedSourceIds":["s1"],"selectedScores":[1.0],"omittedIds":[],"truncated":false}],` +
		`"tools":[{"name":"read_file","description":"reads","inputSchema":{"type":"object"},` +
		`"outputSchema":{"type":"object"},"schemaDigest":"abc"}],` +
		`"visibility":"exaix_submission_only","nativePrompt":"unknown","nativeTools":"unknown",` +
		`"nativeHistory":"unknown"}`
	gotRec, err := decodeAs[ContextRecord](t, recSchema, rec)
	if err != nil {
		t.Fatal(err)
	}
	wantSection := ContextRecordSection{
		Label: "sys", AllocatorSection: "system", AllocatedTokens: 100, ActualTokens: 8,
		SelectedSourceIDs: []string{"s1"}, SelectedScores: []float64{1}, OmittedIDs: []string{},
	}
	schemaFields := map[string]Value{"type": {Kind: KindString, Text: "object"}}
	wantTool := ContextRecordTool{
		Name: "read_file", Description: "reads", InputSchema: schemaFields, OutputSchema: schemaFields,
		SchemaDigest: "abc",
	}
	if !reflect.DeepEqual(gotRec.Sections, []ContextRecordSection{wantSection}) ||
		!reflect.DeepEqual(gotRec.Tools, []ContextRecordTool{wantTool}) ||
		gotRec.OriginalTokenCount != 10 || gotRec.FinalTokenCount != 8 || gotRec.PromptText != "hello" {
		t.Errorf("record with section and tool payload = %+v", gotRec)
	}
	assertRejected(t, recSchema, strings.Replace(rec, `"exaix_submission_only"`, `"full"`, 1), "visibility")
	assertRejected(t, recSchema, strings.Replace(rec, `"nativePrompt":"unknown"`, `"nativePrompt":"seen"`, 1),
		"nativePrompt")
	assertRejected(t, recSchema, strings.Replace(rec, `"truncated":false`, `"truncated":false,"x":1`, 1),
		"unrecognized")
}

func TestMilestoneEventSchema(t *testing.T) {
	t.Parallel()
	const schema = "milestone_event.ExecutionMilestoneSchema"

	valid := `{"milestoneId":"123e4567-e89b-42d3-a456-426614174000","traceId":"tr-1",` +
		`"milestoneType":"flow.step.completed","occurredAt":"2026-01-01T00:00:00Z",` +
		`"summary":"Step finished cleanly","progressHint":{"stepsCompleted":2,"stepsTotal":5},` +
		`"extra":"ignored"}`
	got, err := decodeAs[ExecutionMilestone](t, schema, valid)
	wantHint := MilestoneProgressHint{StepsCompleted: Set(2), StepsTotal: Set(5)}
	if err != nil || got.MilestoneType != MilestoneFlowStepCompleted || got.RequiresAttention ||
		got.ProgressHint != Set(wantHint) || !got.AttentionReason.IsAbsent() || got.TraceID != "tr-1" ||
		got.OccurredAt != "2026-01-01T00:00:00Z" || got.Summary != "Step finished cleanly" {
		t.Fatalf("milestone: %v %+v", err, got)
	}
	assertRejected(t, schema, strings.Replace(valid, `"flow.step.completed"`, `"flow.magic"`, 1), "milestoneType")
	assertRejected(t, schema, strings.Replace(valid, `"Step finished cleanly"`, `"bad\nline"`, 1), "summary")
	assertRejected(t, schema, strings.Replace(valid, `"stepsTotal":5`, `"stepsTotal":0`, 1), "stepsTotal")
}

func TestStreamingEventSchema(t *testing.T) {
	t.Parallel()
	const streamSchema = "streaming_event.ZStreamingEvent"

	stream := `{"eventId":"123e4567-e89b-42d3-a456-426614174000","traceId":"tr-1",` +
		`"timestamp":"2026-01-01T00:00:00Z","type":"agent.heartbeat","payload":{"ok":true},"extra":"stripped"}`
	gotStream, err := decodeAs[StreamingEvent](t, streamSchema, stream)
	if err != nil || gotStream.Type != StreamingEventHeartbeat || gotStream.TraceID != "tr-1" ||
		gotStream.Timestamp != "2026-01-01T00:00:00Z" || len(gotStream.Payload) != 1 ||
		gotStream.Payload["ok"].Kind != KindBool || !gotStream.Payload["ok"].Bool {
		t.Fatalf("streaming event: %v %+v", err, gotStream)
	}
	assertRejected(t, streamSchema, strings.Replace(stream, `"agent.heartbeat"`, `"unknown.event"`, 1), "type")
	assertRejected(t, streamSchema, strings.Replace(stream, `{"ok":true}`, `[]`, 1), "payload")
}
