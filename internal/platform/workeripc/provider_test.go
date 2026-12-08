package workeripc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
)

func TestProviderCompleteOperationLimits(t *testing.T) {
	token := strings.Repeat("a", 64)
	prompt := strings.Repeat("\x00", attempt.MaxCompletionPromptBytes)
	valid := Request{Version: ProtocolVersion, Op: attempt.IPCOpProviderComplete, Token: token, Prompt: &prompt}
	line, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(line)
	promptField := `"prompt":"` + strings.Repeat(`\u0000`, len(prompt)) + `"`
	bad := attempt.IPCReasonBadRequest
	for _, tc := range []struct {
		name, line, wantReason string
	}{
		{name: "max prompt", line: encoded},
		{name: "null", line: strings.Replace(encoded, promptField, `"prompt":null`, 1), wantReason: bad},
		{name: "wrong version", line: strings.Replace(encoded, `"v":1`, `"v":2`, 1), wantReason: bad},
		{name: "oversized prompt", line: strings.TrimSuffix(encoded, `"}`) + `x"}`, wantReason: bad},
		{
			name: "foreign token", line: strings.Replace(encoded, token, strings.Repeat("b", 64), 1),
			wantReason: attempt.IPCReasonUnauthorized,
		},
		{name: "report present", line: strings.TrimSuffix(encoded, "}") + `,"report":null}`, wantReason: bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, refused, ok := decodeRequest([]byte(tc.line), token)
			if tc.wantReason == "" && (!ok || req.Prompt == nil || *req.Prompt != prompt) {
				t.Fatalf("valid prompt refused: %+v", refused)
			}
			if tc.wantReason != "" && (ok || refused.Reason != tc.wantReason) {
				t.Fatalf("request accepted or wrong refusal: %+v", refused)
			}
		})
	}
}

func TestProviderCompleteOperationLimitsReply(t *testing.T) {
	const prefix = `{"v":1,"ok":true,"completion":{"model":"fixture","content":"reply","finish_reason":"stop"}}`
	maxFrame := prefix + strings.Repeat(" ", MaxLineBytes-len(prefix)-1) + "\n"
	for _, tc := range []struct {
		name, line string
		want       bool
	}{
		{name: "max reply", line: maxFrame, want: true},
		{name: "over limit", line: " " + maxFrame},
		{name: "unknown member", line: strings.TrimSuffix(prefix, "}") + `,"extra":1}`},
		{name: "explicit null error on success", line: strings.TrimSuffix(prefix, "}") + `,"error":null}`},
		{name: "missing ok", line: `{"v":1,"error":"scope_denied"}`},
		{name: "unexpected reason", line: `{"v":1,"ok":false,"error":"upstream raw error"}`},
		{name: "typed refusal", line: `{"v":1,"ok":false,"error":"destination_unregistered"}`, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, valid := decodeCompletionResponse([]byte(tc.line)); valid != tc.want {
				t.Fatalf("valid = %v, want %v", valid, tc.want)
			}
		})
	}
}

func TestProviderCompleteCallSiteField(t *testing.T) {
	token := strings.Repeat("a", 64)
	base := `{"v":1,"op":"provider_complete","token":"` + token + `","prompt":"hello"`
	bad := attempt.IPCReasonBadRequest
	longID := strings.Repeat("s", attempt.MaxCallSiteBytes)
	const cs = `,"call_site":`
	for _, tc := range []struct {
		name, tail, wantReason string
		want                   *attempt.CallSite
	}{
		{name: "absent", tail: `}`},
		{
			name: "valid", tail: cs + `{"scenarioId":"smoke","stepId":"plan","flowStepId":"draft","callIndex":2}}`,
			want: &attempt.CallSite{ScenarioID: "smoke", StepID: "plan", FlowStepID: new("draft"), CallIndex: 2},
		},
		{name: "oversized", tail: cs + `{"scenarioId":"` + longID + `","stepId":"p","callIndex":0}}`, wantReason: bad},
		{name: "negative index", tail: cs + `{"scenarioId":"s","stepId":"p","callIndex":-1}}`, wantReason: bad},
		{name: "fractional index", tail: cs + `{"scenarioId":"s","stepId":"p","callIndex":0.5}}`, wantReason: bad},
		{name: "missing step", tail: cs + `{"scenarioId":"s","callIndex":0}}`, wantReason: bad},
		{name: "extra member", tail: cs + `{"scenarioId":"s","stepId":"p","callIndex":0,"x":1}}`, wantReason: bad},
		{name: "null", tail: cs + `null}`, wantReason: bad},
		{name: "extra field", tail: cs + `{"scenarioId":"s","stepId":"p","callIndex":0},"x":1}`, wantReason: bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, refused, ok := decodeRequest([]byte(base+tc.tail), token)
			if tc.wantReason != "" {
				if ok || refused.Reason != tc.wantReason {
					t.Fatalf("request accepted or wrong refusal: %+v", refused)
				}
				return
			}
			if !ok || !attempt.SameCallSite(req.CallSite, tc.want) {
				t.Fatalf("got %+v, %+v; want call site %+v", req.CallSite, refused, tc.want)
			}
		})
	}
	ping := `{"v":1,"op":"ping","token":"` + token + `","call_site":{"scenarioId":"s","stepId":"p","callIndex":0}}`
	if _, refused, ok := decodeRequest([]byte(ping), token); ok || refused.Reason != bad {
		t.Fatalf("ping with a call site: %+v", refused)
	}
}
