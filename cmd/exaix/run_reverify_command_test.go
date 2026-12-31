//go:build linux

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func runReverifyInProcess(args ...string) result {
	var stdout, stderr bytes.Buffer
	code := runController(args, &stdout, &stderr)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

//nolint:gocognit // The test covers usage, both outputs, framing and refusal in one end-to-end table.
func TestRunReverifyCLIUsageAndAnswers(t *testing.T) {
	t.Run("usage and invalid arguments", func(t *testing.T) {
		usage := result{code: wantUsage, stderr: "usage: " + runReverifySyntax + "\n"}
		for _, args := range [][]string{
			{"run", "reverify"},
			{"run", "reverify", ""},
			{"run", "reverify", string(planControllerRunID), "--request-id= bad"},
			{"run", "reverify", string(planControllerRunID), "--request-id=a", "--request-id=b"},
			{"run", "reverify", string(planControllerRunID), "--unknown=1"},
			{"run", "reverify", string(planControllerRunID), "-o", "yaml"},
		} {
			if got := runReverifyInProcess(args...); got != usage {
				t.Errorf("%q = %+v, want %+v", args, got, usage)
			}
		}
		if line := "       " + runReverifySyntax; !strings.Contains(controllerUsage, line) {
			t.Errorf("controller usage does not list %q", line)
		}
	})

	t.Run("answer and control request", func(t *testing.T) {
		root, config := planCLIRoot(t)
		server := &planCLIServer{}
		serveControlSocket(t, root, currentUID(t), server)
		run := func(extra ...string) result {
			args := append([]string{"run", "reverify", string(planControllerRunID), "--config", config}, extra...)
			return runReverifyInProcess(args...)
		}
		resultValue := daemon.RunReverifyResult{
			RunID: planControllerRunID, RequestID: "reverify-1", State: leaf.RunStateVerifying,
			BaseSHA: strings.Repeat("a", 40), PreviousTreeHash: strings.Repeat("b", 40),
			NewTreeHash: strings.Repeat("c", 40), ReverifiedBy: leaf.SubjectID("uid:1000"),
			ReverifiedAt: "2026-01-02T03:04:05.000Z",
		}
		server.answer(daemon.ControlResponse{OK: true, Reverify: &resultValue})
		wantText := "run_id: " + string(planControllerRunID) + "\n" +
			"request_id: reverify-1\nstate: verifying\nbase_sha: " + strings.Repeat("a", 40) + "\n" +
			"previous_tree_hash: " + strings.Repeat("b", 40) + "\n" +
			"new_tree_hash: " + strings.Repeat("c", 40) + "\n" +
			"reverified_by: uid:1000\nreverified_at: 2026-01-02T03:04:05.000Z\n"
		if got := run("--request-id", "reverify-1"); got != (result{stdout: wantText}) {
			t.Fatalf("reverify text = %+v, want %q", got, wantText)
		}
		wantJSON := `{"run_id":"` + string(planControllerRunID) + `","request_id":"reverify-1",` +
			`"state":"verifying","base_sha":"` + strings.Repeat("a", 40) + `",` +
			`"previous_tree_hash":"` + strings.Repeat("b", 40) + `",` +
			`"new_tree_hash":"` + strings.Repeat("c", 40) + `",` +
			`"reverified_by":"uid:1000","reverified_at":"2026-01-02T03:04:05.000Z"}` + "\n"
		if got := run("--request-id", "reverify-1", "-o", "json"); got != (result{stdout: wantJSON}) {
			t.Fatalf("reverify JSON = %+v, want %q", got, wantJSON)
		}
		requests := server.requests()
		if len(requests) != 2 || requests[0].Op != daemon.ControlOpRunReverify ||
			requests[0].RunID != planControllerRunID || requests[0].RequestID != "reverify-1" {
			t.Fatalf("reverify requests = %+v", requests)
		}
		if got := run("--request-id", "reverify-1"); got.code != wantOK {
			t.Fatalf("reverify retry = %+v", got)
		}
		server.answer(daemon.ControlResponse{Reason: daemon.ReverifyReasonTreeUnchanged})
		if got := run("--request-id", "reverify-1"); got != (result{
			code: exitPlanRefused, stderr: daemon.ReverifyReasonTreeUnchanged + "\n",
		}) {
			t.Fatalf("reverify refusal = %+v", got)
		}
	})
}
