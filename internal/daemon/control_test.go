package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestDecodeControlRequestPortalFields(t *testing.T) {
	const read = `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"grant-1","path":"guide.md"}`
	valid := []struct {
		line string
		want ControlRequest
	}{
		{read, ControlRequest{
			Version: 1, Op: "portal.file.read", Portal: "docs", GrantID: "grant-1", Path: "guide.md",
		}},
		{`{"v":1,"op":"status"}`, ControlRequest{Version: 1, Op: "status"}},
		{`{"v":1,"op":"config.reload"}`, ControlRequest{Version: 1, Op: "config.reload"}},
		{`{"v":1,"op":"stop","instance_id":"one"}`, ControlRequest{Version: 1, Op: "stop", InstanceID: "one"}},
	}
	for _, tc := range valid {
		if got, ok := DecodeControlRequest([]byte(tc.line)); !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("decode %s: got %+v, %t, want %+v", tc.line, got, ok, tc.want)
		}
	}
	invalid := map[string]string{
		"missing portal":         strings.Replace(read, `"portal":"docs",`, "", 1),
		"missing grant":          strings.Replace(read, `"grant_id":"grant-1",`, "", 1),
		"missing path":           strings.Replace(read, `,"path":"guide.md"`, "", 1),
		"empty path":             strings.Replace(read, "guide.md", "", 1),
		"control in path":        strings.Replace(read, "guide.md", `guide\u007f.md`, 1),
		"principal":              strings.TrimSuffix(read, "}") + `,"principal":"claimed"}`,
		"tenant":                 strings.TrimSuffix(read, "}") + `,"tenant":"claimed"}`,
		"peer":                   strings.TrimSuffix(read, "}") + `,"peer":{"UID":0}}`,
		"instance":               strings.TrimSuffix(read, "}") + `,"instance_id":null}`,
		"ttl":                    strings.TrimSuffix(read, "}") + `,"ttl_seconds":1}`,
		"duplicate path":         strings.TrimSuffix(read, "}") + `,"path":"another"}`,
		"incorrect case":         strings.Replace(read, `"portal"`, `"Portal"`, 1),
		"status with path":       `{"v":1,"op":"status","path":null}`,
		"status instance":        `{"v":1,"op":"status","instance_id":null}`,
		"status with body":       `{"v":1,"op":"status","request":null}`,
		"stop with portal":       `{"v":1,"op":"stop","instance_id":"one","portal":"docs"}`,
		"config reload instance": `{"v":1,"op":"config.reload","instance_id":"one"}`,
		"config reload portal":   `{"v":1,"op":"config.reload","portal":"docs"}`,
		"trailing JSON":          read + " {}",
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if req, ok := DecodeControlRequest([]byte(line)); ok {
				t.Errorf("accepted invalid request %+v", req)
			}
		})
	}
}

func TestRejectedPortalOp(t *testing.T) {
	cases := []struct {
		name, line, want string
	}{
		{"claimed principal", `{"op":"portal.file.read","principal":"claimed"}`, "portal.file.read"},
		{"unregistered", `{"op":"portal.file.write","portal":"claimed"}`, "unknown"},
		{"status with extra field", `{"op":"status","extra":true}`, ""},
		{"invalid JSON", `{"op":"portal.file.read"`, ""},
		{"trailing object", `{"op":"portal.file.read"}{}`, ""},
		{"duplicate op", `{"op":"portal.file.read","op":"status"}`, ""},
		{"duplicate claim", `{"op":"portal.file.read","claim":1,"claim":2}`, "portal.file.read"},
		{"array", `[{"op":"portal.file.read"}]`, ""},
		{"non-string op", `{"op":123}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := RejectedPortalOp([]byte(tc.line))
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("got %q, %t, want %q, %t", got, ok, tc.want, tc.want != "")
			}
		})
	}
}

func TestPortalControlRefusesBeforeReadyAndWhileStopping(t *testing.T) {
	journal := &portalRefusalRecorder{}
	s := &service{
		startup: Startup{
			InstanceID: "instance",
			Journal:    journal,
			Clock:      func() time.Time { return time.Unix(100, 0) },
			NewID:      func() (string, error) { return "refusal-trace", nil },
		},
		logger: slog.New(slog.DiscardHandler),
	}
	for _, tc := range []struct {
		state  State
		reason string
	}{
		{StateStarting, "not_ready"},
		{StateStopping, "stopping"},
	} {
		s.setState(tc.state)
		handled := s.HandleControl(t.Context(), ControlRequest{Op: "portal.file.read"})
		rejected := s.RejectControl(t.Context(), PeerIdentity{}, "unknown", "unregistered_action")
		assertPortalStateRefusal(t, handled, tc.reason)
		assertPortalStateRefusal(t, rejected, tc.reason)
		for _, op := range []string{"portal.file.read", "unknown"} {
			journal.assertNext(t, op, tc.reason)
		}
	}
}

func assertPortalStateRefusal(t *testing.T, got ControlResponse, reason string) {
	t.Helper()
	if got.OK || got.Reason != reason || got.TraceID != "refusal-trace" {
		t.Errorf("got %+v, want refusal %q with trace", got, reason)
	}
}

type portalRefusalRecorder struct {
	rows []l1.JournalInput
}

func (r *portalRefusalRecorder) EnsureSchema(context.Context) error { return nil }

func (r *portalRefusalRecorder) AppendInputs(_ context.Context, rows []l1.JournalInput) (l1.JournalAck, error) {
	r.rows = append(r.rows, rows...)
	return l1.JournalAck{Rows: len(rows)}, nil
}

func (r *portalRefusalRecorder) assertNext(t *testing.T, op, reason string) {
	t.Helper()
	if len(r.rows) == 0 {
		t.Fatal("portal state refusal was not journaled")
	}
	row := r.rows[0]
	r.rows = r.rows[1:]
	if row.TraceID != "refusal-trace" || row.ActionType != EventControlRefused ||
		!strings.Contains(string(row.Payload), `"reason":"`+reason+`"`) ||
		!strings.Contains(string(row.Payload), `"op":"`+op+`"`) {
		t.Errorf("unexpected portal state refusal: %+v payload=%s", row, row.Payload)
	}
}

func TestValidatePortalReadPathByteBound(t *testing.T) {
	const validBytes = 1024
	if !ValidPortalReadPath(strings.Repeat("é", validBytes/2)) ||
		ValidPortalReadPath(strings.Repeat("é", validBytes/2)+"x") {
		t.Fatal("portal path bound must count bytes")
	}
}

func assertDecodePortalGrantAck(t *testing.T) {
	t.Helper()
	const ack = `{"v":1,"op":"portal.grant.ack"}`
	got, ok := DecodeControlRequest([]byte(ack))
	if !ok || got.Op != ControlOpPortalGrantAck || got.Portal != "" || got.GrantID != "" || got.TTLSeconds != nil {
		t.Errorf("decode ack: got %+v, %t", got, ok)
	}
}

func TestDecodePortalManagementFields(t *testing.T) {
	const activate = `{"v":1,"op":"portal.activate","portal":"docs"}`
	const deactivate = `{"v":1,"op":"portal.deactivate","portal":"docs"}`
	const issue = `{"v":1,"op":"portal.grant.issue","portal":"docs"}`
	const revoke = `{"v":1,"op":"portal.grant.revoke","grant_id":"grant-1"}`
	for _, line := range []string{activate, deactivate, issue} {
		if got, ok := DecodeControlRequest([]byte(line)); !ok || got.Portal != "docs" || got.TTLSeconds != nil {
			t.Errorf("decode %s: got %+v, %t", line, got, ok)
		}
	}
	assertDecodePortalGrantAck(t)
	if got, ok := DecodeControlRequest([]byte(revoke)); !ok || got.GrantID != "grant-1" || got.Portal != "" {
		t.Errorf("decode %s: got %+v, %t", revoke, got, ok)
	}
	maximumTTL := strings.TrimSuffix(issue, "}") + `,"ttl_seconds":3600}`
	got, maxOK := DecodeControlRequest([]byte(maximumTTL))
	if !maxOK || got.TTLSeconds == nil || *got.TTLSeconds != 3600 {
		t.Errorf("maximum TTL decode: %+v, %t", got, maxOK)
	}
	assertRejectedPortalManagementLines(t, activate, deactivate, issue, revoke)
	for _, op := range []string{"portal.grant.issue", "portal.grant.revoke", "portal.deactivate"} {
		rejected := `{"op":"` + op + `","tenant":"claimed"}`
		if gotOp, projected := RejectedPortalOp([]byte(rejected)); !projected || gotOp != op {
			t.Errorf("rejection projection for %s: %q, %t", op, gotOp, projected)
		}
	}
}

func assertRejectedPortalManagementLines(t *testing.T, activate, deactivate, issue, revoke string) {
	t.Helper()
	for _, line := range []string{
		strings.TrimSuffix(activate, "}") + `,"ttl_seconds":null}`,
		strings.TrimSuffix(activate, "}") + `,"path":"x"}`,
		strings.TrimSuffix(deactivate, "}") + `,"ttl_seconds":10}`,
		strings.TrimSuffix(deactivate, "}") + `,"grant_id":"grant-1"}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":3601}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":0}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":null}`,
		strings.TrimSuffix(issue, "}") + `,"ttl_seconds":18446744073709551616}`,
		strings.TrimSuffix(issue, "}") + `,"grant_id":null}`,
		strings.TrimSuffix(revoke, "}") + `,"portal":"docs"}`,
		strings.TrimSuffix(revoke, "}") + `,"ttl_seconds":10}`,
		strings.TrimSuffix(`{"v":1,"op":"portal.grant.ack"}`, "}") + `,"portal":"docs"}`,
		strings.TrimSuffix(`{"v":1,"op":"portal.grant.ack"}`, "}") + `,"grant_id":"grant-1"}`,
		strings.TrimSuffix(`{"v":1,"op":"portal.grant.ack"}`, "}") + `,"instance_id":"one"}`,
		`{"v":1,"op":"portal.activate"}`,
		`{"v":1,"op":"portal.deactivate"}`,
		`{"v":1,"op":"portal.grant.revoke"}`,
		`{"v":1,"op":"portal.grant.revoke","grant_id":""}`,
		`{"v":1,"op":"portal.grant.revoke","grant_id":null}`,
	} {
		if got, ok := DecodeControlRequest([]byte(line)); ok {
			t.Errorf("accepted %s as %+v", line, got)
		}
	}
}

func TestDecodeAttemptRunIsStrict(t *testing.T) {
	const image = "registry.example/worker@sha256:" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const run = `{"v":1,"op":"attempt.run","attempt":{"image":"` + image +
		`","task":"probe","role":"coder","lang":"go","timeout_ms":5000}}`
	got, ok := DecodeControlRequest([]byte(run))
	want := AttemptRunRequest{Image: image, Task: "probe", Role: "coder", Lang: "go", TimeoutMS: 5000}
	if !ok || got.Op != ControlOpAttemptRun || got.Attempt == nil || *got.Attempt != want {
		t.Fatalf("decode attempt.run: got %+v (%+v), %t", got, got.Attempt, ok)
	}
	if got.Attempt.EffectiveTimeout() != 5*time.Second {
		t.Fatalf("effective timeout = %v", got.Attempt.EffectiveTimeout())
	}
	if def := (AttemptRunRequest{}).EffectiveTimeout(); def != attempt.DefaultAttemptTimeout {
		t.Fatalf("default timeout = %v", def)
	}
	invalid := map[string]string{
		"unknown attempt member": strings.Replace(run, `"task"`, `"tool":"x","task"`, 1),
		"missing attempt":        `{"v":1,"op":"attempt.run"}`,
		"null attempt":           `{"v":1,"op":"attempt.run","attempt":null}`,
		"empty image":            strings.Replace(run, image, "", 1),
		"missing task":           strings.Replace(run, `"task":"probe",`, "", 1),
		"timeout below minimum":  strings.Replace(run, "5000", "4999", 1),
		"timeout above maximum":  strings.Replace(run, "5000", "600001", 1),
		"negative timeout":       strings.Replace(run, "5000", "-1", 1),
		"portal field":           strings.TrimSuffix(run, "}") + `,"portal":"docs"}`,
		"instance field":         strings.TrimSuffix(run, "}") + `,"instance_id":"one"}`,
		"attempt on status":      `{"v":1,"op":"status","attempt":{}}`,
		"attempt on portal read": `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"g",` +
			`"path":"a","attempt":{}}`,
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if req, ok := DecodeControlRequest([]byte(line)); ok {
				t.Errorf("accepted invalid request %+v", req)
			}
		})
	}
}

func TestDecodeAttemptRunCallSite(t *testing.T) {
	const image = "registry.example/worker@sha256:" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const site = `{"scenarioId":"smoke","stepId":"plan","callIndex":3}`
	complete := func(extra string) string {
		return `{"v":1,"op":"attempt.run","attempt":{"image":"` + image + `","task":"complete","prompt":"hi"` +
			extra + `}}`
	}
	got, ok := DecodeControlRequest([]byte(complete(`,"call_site":` + site)))
	want := attempt.CallSite{ScenarioID: "smoke", StepID: "plan", CallIndex: 3}
	if !ok || got.Attempt == nil || got.Attempt.CallSite == nil || *got.Attempt.CallSite != want {
		t.Fatalf("decode call site: got %+v, %t", got.Attempt, ok)
	}
	if got, ok := DecodeControlRequest([]byte(complete(""))); !ok || got.Attempt.CallSite != nil {
		t.Fatalf("decode without call site: got %+v, %t", got.Attempt, ok)
	}
	invalid := map[string]string{
		"null call site": complete(`,"call_site":null`),
		"negative index": complete(`,"call_site":{"scenarioId":"s","stepId":"p","callIndex":-1}`),
		"unknown member": complete(`,"call_site":{"scenarioId":"s","stepId":"p","callIndex":0,"x":1}`),
		"call site on probe": `{"v":1,"op":"attempt.run","attempt":{"image":"` + image +
			`","task":"probe","call_site":` + site + `}}`,
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if req, ok := DecodeControlRequest([]byte(line)); ok {
				t.Errorf("accepted invalid request %+v", req.Attempt)
			}
		})
	}
}

func TestDecodeRequestClarify(t *testing.T) {
	const answer = `{"v":1,"op":"request.clarify","request_id":"request-12345678",` +
		`"answers":[{"question_id":"q1-1","text":"Use src/parser.go."}]}`
	valid := []struct {
		line string
		want ControlRequest
	}{
		{answer, ControlRequest{
			Version: 1, Op: ControlOpRequestClarify, RequestID: "request-12345678",
			Answers: []ClarifyAnswer{{QuestionID: "q1-1", Text: "Use src/parser.go."}},
		}},
		{`{"v":1,"op":"request.clarify","request_id":"request-12345678"}`, ControlRequest{
			Version: 1, Op: ControlOpRequestClarify, RequestID: "request-12345678",
		}},
		{`{"v":1,"op":"request.clarify","request_id":""}`, ControlRequest{Version: 1, Op: ControlOpRequestClarify}},
		{`{"v":1,"op":"request.clarify","request_id":"../x"}`, ControlRequest{
			Version: 1, Op: ControlOpRequestClarify, RequestID: "../x",
		}},
		{strings.Replace(answer, `}]}`, `},{"question_id":"q1-1","text":"again"}]}`, 1), ControlRequest{
			Version: 1, Op: ControlOpRequestClarify, RequestID: "request-12345678",
			Answers: []ClarifyAnswer{
				{QuestionID: "q1-1", Text: "Use src/parser.go."}, {QuestionID: "q1-1", Text: "again"},
			},
		}},
	}
	for _, tc := range valid {
		if got, ok := DecodeControlRequest([]byte(tc.line)); !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("decode %s: got %+v, %t, want %+v", tc.line, got, ok, tc.want)
		}
	}
	six := strings.Repeat(`{"question_id":"q1-1","text":"a"},`, maxClarifyAnswers) + `{"question_id":"q1-1","text":"a"}`
	invalid := map[string]string{
		"unknown member":         strings.TrimSuffix(answer, "}") + `,"round":1}`,
		"unknown answer member":  strings.Replace(answer, `"text"`, `"round":1,"text"`, 1),
		"portal member":          strings.TrimSuffix(answer, "}") + `,"portal":"docs"}`,
		"trace member":           strings.TrimSuffix(answer, "}") + `,"trace_id":"t"}`,
		"mistyped request id":    strings.Replace(answer, `"request-12345678"`, `12`, 1),
		"mistyped answers":       `{"v":1,"op":"request.clarify","request_id":"r","answers":"a"}`,
		"mistyped answer text":   strings.Replace(answer, `"Use src/parser.go."`, `7`, 1),
		"absent request id":      `{"v":1,"op":"request.clarify","answers":[]}`,
		"sixth answer":           `{"v":1,"op":"request.clarify","request_id":"r","answers":[` + six + `]}`,
		"request id on status":   `{"v":1,"op":"status","request_id":"r"}`,
		"answers on status":      `{"v":1,"op":"status","answers":null}`,
		"request id on submit":   `{"v":1,"op":"request.submit","request_id":"r"}`,
		"answers on attempt run": `{"v":1,"op":"attempt.run","answers":[],"attempt":{}}`,
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if req, ok := DecodeControlRequest([]byte(line)); ok {
				t.Errorf("accepted invalid request %+v", req)
			}
		})
	}
}

func TestDecodeRunReverifyControl(t *testing.T) {
	const runMember = `"run_id":"11111111-1111-4111-8111-111111111111"`
	const requestMember = `"request_id":"reverify-1"`
	valid := `{"v":1,"op":"run.reverify",` + runMember + `,` + requestMember + `}`
	got, ok := DecodeControlRequest([]byte(valid))
	if !ok || got.Version != ControlProtocolVersion || got.Op != ControlOpRunReverify ||
		string(got.RunID) != "11111111-1111-4111-8111-111111111111" || got.RequestID != "reverify-1" {
		t.Fatalf("decode run.reverify = %+v, %t", got, ok)
	}
	invalid := map[string]string{
		"unknown member":    strings.TrimSuffix(valid, "}") + `,"plan_digest":"` + strings.Repeat("a", 64) + `"}`,
		"missing run id":    `{"v":1,"op":"run.reverify",` + requestMember + `}`,
		"missing request":   `{"v":1,"op":"run.reverify",` + runMember + `}`,
		"empty request":     `{"v":1,"op":"run.reverify",` + runMember + `,"request_id":""}`,
		"control request":   `{"v":1,"op":"run.reverify",` + runMember + `,"request_id":"a\u0001"}`,
		"control run id":    `{"v":1,"op":"run.reverify","run_id":"run\n",` + requestMember + `}`,
		"duplicate request": valid[:strings.LastIndex(valid, "}")] + `,` + requestMember + `}`,
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if req, accepted := DecodeControlRequest([]byte(line)); accepted {
				t.Errorf("accepted invalid run.reverify %+v", req)
			}
		})
	}
}

func TestControlAttemptRunCannotCarryPlanningTools(t *testing.T) {
	const image = "registry.example/worker@sha256:" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	line := `{"v":1,"op":"attempt.run","attempt":{"image":"` + image +
		`","task":"probe","role":"coder","planning_tools":{"binding":{},"loop":{}}}}`
	if req, ok := DecodeControlRequest([]byte(line)); ok {
		t.Fatalf("accepted planning_tools on the control wire: %+v", req)
	}
	valid := `{"v":1,"op":"attempt.run","attempt":{"image":"` + image + `","task":"probe","role":"coder"}}`
	req, ok := DecodeControlRequest([]byte(valid))
	if !ok || req.Attempt == nil || req.Attempt.PlanningTools != nil {
		t.Fatalf("decoded attempt = %+v, ok=%t", req.Attempt, ok)
	}
	encoded, err := json.Marshal(AttemptRunRequest{
		Image: image, Task: AttemptTaskPlan, Role: "coder",
		PlanningTools: &PlanningToolsSpec{Binding: PortalBinding{Alias: "docs"}},
	})
	if err != nil || strings.Contains(string(encoded), "planning_tools") {
		t.Fatalf("encoded attempt leaked planning tools: %s, %v", encoded, err)
	}
}

const (
	planFrameRunID    = "11111111-2222-4333-8444-555555555555"
	planFrameDigest   = "abababababababababababababababababababababababababababababababab"
	planFrameRequest  = "approve-request-1"
	planFrameFeedback = "split step two"
	planShowFrame     = `{"v":1,"op":"plan.show","run_id":"` + planFrameRunID + `"}`
	planApproveFrame  = `{"v":1,"op":"plan.approve","run_id":"` + planFrameRunID +
		`","plan_digest":"` + planFrameDigest + `","request_id":"` + planFrameRequest + `"}`
	planRejectFrame = `{"v":1,"op":"plan.reject","run_id":"` + planFrameRunID +
		`","plan_digest":"` + planFrameDigest + `","request_id":"` + planFrameRequest + `"}`
	planReviseFrame = `{"v":1,"op":"plan.revise","run_id":"` + planFrameRunID +
		`","plan_digest":"` + planFrameDigest + `","request_id":"` + planFrameRequest +
		`","feedback":"` + planFrameFeedback + `"}`
)

func TestPlanControlStrictFrames(t *testing.T) {
	t.Run("accepted frames", assertPlanFramesAccepted)
	t.Run("refused frames", assertPlanFramesRefused)
	t.Run("request limit counts the newline", assertPlanFrameLimit)
	t.Run("revise feedback fits the frame limit", assertPlanReviseFeedbackFrame)
	t.Run("other operations keep their limits", func(t *testing.T) {
		long := `{"v":1,"op":"status"}` + strings.Repeat(" ", MaxPlanControlRequestBytes)
		if _, ok := DecodeControlRequest([]byte(long)); !ok {
			t.Error("a long status frame is refused by the plan limit")
		}
	})
}

func assertPlanFramesAccepted(t *testing.T) {
	approve := ControlRequest{
		Version: 1, Op: ControlOpPlanApprove, RunID: planFrameRunID,
		PlanDigest: planFrameDigest, RequestID: planFrameRequest,
	}
	reject := ControlRequest{
		Version: 1, Op: ControlOpPlanReject, RunID: planFrameRunID,
		PlanDigest: planFrameDigest, RequestID: planFrameRequest,
	}
	revise := ControlRequest{
		Version: 1, Op: ControlOpPlanRevise, RunID: planFrameRunID,
		PlanDigest: planFrameDigest, RequestID: planFrameRequest, Feedback: planFrameFeedback,
	}
	show := ControlRequest{Version: 1, Op: ControlOpPlanShow, RunID: planFrameRunID}
	reordered := `{"request_id":"r","plan_digest":"` + planFrameDigest + `","run_id":"x","op":"plan.approve","v":1}`
	valid := map[string]ControlRequest{
		planShowFrame: show,
		`{"run_id":"` + planFrameRunID + `","op":"plan.show","v":1}`: show,
		planApproveFrame: approve,
		planRejectFrame:  reject,
		planReviseFrame:  revise,
		reordered: {
			Version: 1, Op: ControlOpPlanApprove, RunID: "x", PlanDigest: planFrameDigest, RequestID: "r",
		},
	}
	for line, want := range valid {
		got, ok := DecodeControlRequest([]byte(line + "\n"))
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("decode %s: got %+v, %t, want %+v", line, got, ok, want)
		}
		if got.Peer != (PeerIdentity{}) {
			t.Errorf("decode %s set the peer %+v", line, got.Peer)
		}
	}
}

func assertPlanFramesRefused(t *testing.T) {
	for name, line := range refusedPlanFrames(t) {
		t.Run(name, func(t *testing.T) {
			if req, ok := DecodeControlRequest([]byte(line + "\n")); ok {
				t.Errorf("accepted invalid frame %s as %+v", line, req)
			}
		})
	}
}

func refusedPlanFrames(t *testing.T) map[string]string {
	t.Helper()
	with := func(frame, member string) string { return strings.TrimSuffix(frame, "}") + "," + member + "}" }
	replace := func(frame, from, to string) string {
		if !strings.Contains(frame, from) {
			t.Fatalf("frame %s lacks %s", frame, from)
		}
		return strings.Replace(frame, from, to, 1)
	}
	runMember := `"run_id":"` + planFrameRunID + `"`
	digestMember := `"plan_digest":"` + planFrameDigest + `"`
	requestMember := `"request_id":"` + planFrameRequest + `"`
	return map[string]string{
		"show missing run id":          `{"v":1,"op":"plan.show"}`,
		"show null run id":             `{"v":1,"op":"plan.show","run_id":null}`,
		"show empty run id":            `{"v":1,"op":"plan.show","run_id":""}`,
		"show numeric run id":          `{"v":1,"op":"plan.show","run_id":7}`,
		"show object run id":           `{"v":1,"op":"plan.show","run_id":{}}`,
		"show control run id":          `{"v":1,"op":"plan.show","run_id":"a\u0001b"}`,
		"show padded run id":           `{"v":1,"op":"plan.show","run_id":" a"}`,
		"show duplicate run id":        with(planShowFrame, runMember),
		"show duplicate op":            with(planShowFrame, `"op":"plan.show"`),
		"show duplicate version":       with(planShowFrame, `"v":1`),
		"show unknown member":          with(planShowFrame, `"extra":1`),
		"show peer member":             with(planShowFrame, `"peer":{"UID":0}`),
		"show request id":              with(planShowFrame, requestMember),
		"show null request id":         with(planShowFrame, `"request_id":null`),
		"show plan digest":             with(planShowFrame, digestMember),
		"show answers":                 with(planShowFrame, `"answers":[]`),
		"show instance id":             with(planShowFrame, `"instance_id":"i"`),
		"show portal":                  with(planShowFrame, `"portal":"docs"`),
		"show trace":                   with(planShowFrame, `"trace_id":"t"`),
		"show attempt":                 with(planShowFrame, `"attempt":{}`),
		"show wrong version":           replace(planShowFrame, `"v":1`, `"v":2`),
		"show missing version":         replace(planShowFrame, `"v":1,`, ``),
		"approve missing run id":       replace(planApproveFrame, runMember+",", ``),
		"approve missing digest":       replace(planApproveFrame, digestMember+",", ``),
		"approve missing request id":   replace(planApproveFrame, `,`+requestMember, ``),
		"approve short digest":         replace(planApproveFrame, planFrameDigest, planFrameDigest[:63]),
		"approve upper digest":         replace(planApproveFrame, planFrameDigest, strings.ToUpper(planFrameDigest)),
		"approve digest not hex":       replace(planApproveFrame, planFrameDigest, strings.Repeat("g", 64)),
		"approve numeric digest":       replace(planApproveFrame, `"`+planFrameDigest+`"`, `1`),
		"approve null digest":          replace(planApproveFrame, `"`+planFrameDigest+`"`, `null`),
		"approve empty request id":     replace(planApproveFrame, `"`+planFrameRequest+`"`, `""`),
		"approve null request id":      replace(planApproveFrame, `"`+planFrameRequest+`"`, `null`),
		"approve numeric request id":   replace(planApproveFrame, `"`+planFrameRequest+`"`, `5`),
		"approve control request id":   replace(planApproveFrame, planFrameRequest, `a\nb`),
		"approve numeric run id":       replace(planApproveFrame, `"`+planFrameRunID+`"`, `5`),
		"approve duplicate run id":     with(planApproveFrame, runMember),
		"approve duplicate digest":     with(planApproveFrame, digestMember),
		"approve duplicate request id": with(planApproveFrame, requestMember),
		"approve unknown member":       with(planApproveFrame, `"extra":1`),
		"approve peer member":          with(planApproveFrame, `"peer":{"UID":0}`),
		"approve answers":              with(planApproveFrame, `"answers":[]`),
		"approve null answers":         with(planApproveFrame, `"answers":null`),
		"approve instance id":          with(planApproveFrame, `"instance_id":"i"`),
		"approve grant id":             with(planApproveFrame, `"grant_id":"g"`),
		"approve path":                 with(planApproveFrame, `"path":"p"`),
		"approve ttl":                  with(planApproveFrame, `"ttl_seconds":1`),
		"approve request name":         with(planApproveFrame, `"request_name":"a.md"`),
		"approve attempt":              with(planApproveFrame, `"attempt":{}`),
		"approve oversized request id": replace(planApproveFrame, planFrameRequest,
			strings.Repeat("r", MaxPlanControlRequestBytes)),
		"show oversized run id": replace(planShowFrame, planFrameRunID,
			strings.Repeat("a", MaxPlanControlRequestBytes)),
		"reject feedback":             with(planRejectFrame, `"feedback":"why"`),
		"reject duplicate run id":     with(planRejectFrame, runMember),
		"reject duplicate digest":     with(planRejectFrame, digestMember),
		"reject duplicate request id": with(planRejectFrame, requestMember),
		"reject duplicate op":         with(planRejectFrame, `"op":"plan.reject"`),
		"reject duplicate version":    with(planRejectFrame, `"v":1`),
		"reject unknown member":       with(planRejectFrame, `"extra":1`),
		"reject peer member":          with(planRejectFrame, `"peer":{"UID":0}`),
		"reject missing run id":       replace(planRejectFrame, runMember+",", ``),
		"reject missing digest":       replace(planRejectFrame, digestMember+",", ``),
		"reject missing request id":   replace(planRejectFrame, ","+requestMember, ``),
		"revise missing feedback": replace(planReviseFrame,
			`,"feedback":"`+planFrameFeedback+`"`, ``),
		"revise empty feedback": replace(planReviseFrame,
			`"feedback":"`+planFrameFeedback+`"`, `"feedback":""`),
		"revise control feedback": replace(planReviseFrame, planFrameFeedback, `a\nb`),
		"revise invalid UTF-8":    replace(planReviseFrame, planFrameFeedback, "a\xffb"),
		"revise oversized feedback": replace(planReviseFrame, planFrameFeedback,
			strings.Repeat("f", l1.MaxPlanFeedbackBytes+1)),
		"revise duplicate feedback":   with(planReviseFrame, `"feedback":"again"`),
		"revise duplicate run id":     with(planReviseFrame, runMember),
		"revise duplicate digest":     with(planReviseFrame, digestMember),
		"revise duplicate request id": with(planReviseFrame, requestMember),
		"revise duplicate op":         with(planReviseFrame, `"op":"plan.revise"`),
		"revise duplicate version":    with(planReviseFrame, `"v":1`),
		"revise unknown member":       with(planReviseFrame, `"extra":1`),
		"revise peer member":          with(planReviseFrame, `"peer":{"UID":0}`),
		"revise missing run id":       replace(planReviseFrame, runMember+",", ``),
		"revise missing digest":       replace(planReviseFrame, digestMember+",", ``),
		"revise missing request id":   replace(planReviseFrame, requestMember+",", ``),
		"plan fields on status":       `{"v":1,"op":"status",` + runMember + `}`,
		"digest on stop":              `{"v":1,"op":"stop","instance_id":"i",` + digestMember + `}`,
		"run id on reload":            `{"v":1,"op":"config.reload",` + runMember + `}`,
		"run id on portal read": `{"v":1,"op":"portal.file.read","portal":"docs","grant_id":"g","path":"p",` +
			runMember + `}`,
		"digest on portal activate": `{"v":1,"op":"portal.activate","portal":"docs",` + digestMember + `}`,
		"run id on grant ack":       `{"v":1,"op":"portal.grant.ack",` + runMember + `}`,
		"run id on clarify":         `{"v":1,"op":"request.clarify","request_id":"r",` + runMember + `}`,
		"digest on clarify":         `{"v":1,"op":"request.clarify","request_id":"r",` + digestMember + `}`,
		"run id on attempt run":     `{"v":1,"op":"attempt.run",` + runMember + `,"attempt":{}}`,
		"run id on submit":          `{"v":1,"op":"request.submit",` + runMember + `}`,
		"unknown plan operation":    `{"v":1,"op":"plan.list"}`,
	}
}

func assertPlanFrameLimit(t *testing.T) {
	for _, frame := range []string{planShowFrame, planApproveFrame, planRejectFrame, planReviseFrame} {
		atLimit := frame + strings.Repeat(" ", MaxPlanControlRequestBytes-1-len(frame)) + "\n"
		if len(atLimit) != MaxPlanControlRequestBytes {
			t.Fatalf("test line has %d bytes", len(atLimit))
		}
		if _, ok := DecodeControlRequest([]byte(atLimit)); !ok {
			t.Errorf("refused a frame at the limit: %s", frame)
		}
		overLimit := frame + strings.Repeat(" ", MaxPlanControlRequestBytes-len(frame)) + "\n"
		if req, ok := DecodeControlRequest([]byte(overLimit)); ok {
			t.Errorf("accepted a frame over the limit as %+v", req)
		}
	}
}

// assertPlanReviseFeedbackFrame checks that maximal feedback survives JSON escaping within the frame bound.
func assertPlanReviseFeedbackFrame(t *testing.T) {
	t.Helper()
	feedbacks := map[string]string{
		"worst JSON escape": strings.Repeat("<", l1.MaxPlanFeedbackBytes),
		"multibyte UTF-8":   strings.Repeat("\u00e9", l1.MaxPlanFeedbackBytes/2),
	}
	for name, feedback := range feedbacks {
		t.Run(name, func(t *testing.T) { assertReviseFeedbackFitsFrame(t, feedback) })
	}
	assertPlanFeedbackBoundaries(t)
}

func assertReviseFeedbackFitsFrame(t *testing.T, feedback string) {
	t.Helper()
	if len(feedback) > l1.MaxPlanFeedbackBytes {
		t.Fatalf("test feedback has %d bytes, bound %d", len(feedback), l1.MaxPlanFeedbackBytes)
	}
	line, err := json.Marshal(ControlRequest{
		Version: ControlProtocolVersion, Op: ControlOpPlanRevise, RunID: planFrameRunID,
		PlanDigest: planFrameDigest, RequestID: planFrameRequest, Feedback: feedback,
	})
	if err != nil {
		t.Fatal(err)
	}
	frame := append(append([]byte(nil), line...), '\n')
	if len(frame) > MaxPlanControlRequestBytes {
		t.Fatalf("maximal feedback frame = %d bytes, bound %d", len(frame), MaxPlanControlRequestBytes)
	}
	got, ok := DecodeControlRequest(frame)
	if !ok || got.Feedback != feedback {
		t.Fatalf("decode ok = %t, feedback = %q; want %q", ok, got.Feedback, feedback)
	}
	over := append(append([]byte(nil), frame...),
		bytes.Repeat([]byte(" "), MaxPlanControlRequestBytes+1-len(frame))...)
	if _, ok = DecodeControlRequest(over); ok {
		t.Fatal("accepted a revise frame over the limit")
	}
}

func assertPlanFeedbackBoundaries(t *testing.T) {
	t.Helper()
	if !ValidPlanFeedback(strings.Repeat("a", l1.MaxPlanFeedbackBytes)) {
		t.Error("refused feedback at the byte bound")
	}
	if ValidPlanFeedback(strings.Repeat("a", l1.MaxPlanFeedbackBytes+1)) {
		t.Error("accepted feedback over the byte bound")
	}
	for _, bad := range []string{"", "bad\nline", "bad\xff", "bad\u2028line"} {
		if ValidPlanFeedback(bad) {
			t.Errorf("accepted invalid feedback %q", bad)
		}
	}
}
