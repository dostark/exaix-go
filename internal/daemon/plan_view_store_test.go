package daemon

import (
	"encoding/json"
	"testing"
)

func TestPlanViewFailureContract(t *testing.T) {
	t.Parallel()
	err := &PlanViewError{Reason: PlanViewReasonSourceRemoveFailed}
	if err.Error() != PlanViewReasonSourceRemoveFailed {
		t.Fatalf("error text = %q", err.Error())
	}
	raw, marshalErr := json.Marshal(planViewWriteFailedPayload{
		RunID: "run-1", RequestID: "request-1", Reason: err.Reason,
	})
	const want = `{"run_id":"run-1","request_id":"request-1","reason":"source_remove_failed"}`
	if marshalErr != nil || string(raw) != want {
		t.Fatalf("payload = %s, %v, want %s", raw, marshalErr, want)
	}
}
