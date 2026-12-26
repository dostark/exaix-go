//go:build linux

package workeripc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

func executionRequest(t *testing.T, token string) workeripc.Request {
	t.Helper()
	raw, err := workeripc.EncodeExecutionRequest(l0.ProviderRoundRequest{
		Prompt: "execution prompt", CallIndex: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return workeripc.Request{
		Version: workeripc.ProtocolVersion, Op: attempt.IPCOpExecutionComplete, Token: token, Execution: &raw,
	}
}

func TestExecutionCompleteOpClosed(t *testing.T) {
	ch := serveChannel(t, ipcAttemptID, ipcToken)
	valid := executionRequest(t, ipcToken)
	assertExecutionOpDispatches(t, ch.path, valid)
	assertExecutionOpRefusals(t, ch)
	// The client path decodes the long execution response too.
	sent, err := workeripc.Send(context.Background(), ch.path, valid)
	if err != nil || !sent.OK || sent.Execution == nil {
		t.Fatalf("Send execution op = %+v, %v", sent, err)
	}
	round, err := workeripc.DecodeExecutionResponse(*sent.Execution)
	if err != nil || round.Content != "execution reply" {
		t.Fatalf("Send execution response = %+v, %v", round, err)
	}
	calls, refusals := ch.handler.executionSnapshot()
	if calls != 2 || len(refusals) != 3 {
		t.Fatalf("execution handler calls = %d, refusals = %+v", calls, refusals)
	}
}

func assertExecutionOpDispatches(t *testing.T, path string, req workeripc.Request) {
	t.Helper()
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	resp := decodeResponse(t, exchange(t, path, append(line, '\n')))
	if !resp.OK || resp.Execution == nil {
		t.Fatalf("valid execution op response = %+v", resp)
	}
	round, err := workeripc.DecodeExecutionResponse(*resp.Execution)
	if err != nil || round.Content != "execution reply" || round.FinishReason != leaf.ProviderFinishStop {
		t.Fatalf("execution response = %+v, %v", round, err)
	}
}

func assertExecutionOpRefusals(t *testing.T, ch *servedChannel) {
	t.Helper()
	for name, tc := range map[string]struct {
		req    workeripc.Request
		reason string
	}{
		"empty token": {req: executionRequest(t, ""), reason: attempt.IPCReasonUnauthorized},
		"wrong token": {req: executionRequest(t, otherToken), reason: attempt.IPCReasonUnauthorized},
		"unknown op": {
			req: workeripc.Request{
				Version: workeripc.ProtocolVersion, Op: "execution_unknown", Token: ipcToken,
			},
			reason: attempt.IPCReasonBadRequest,
		},
	} {
		t.Run(name, func(t *testing.T) {
			line, err := json.Marshal(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			wantRefusal(t, exchange(t, ch.path, append(line, '\n')), tc.reason)
		})
	}
}
