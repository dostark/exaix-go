package journalstore

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	clarifyRequest = leaf.RequestID("request-12345678")
	clarifyOther   = leaf.RequestID("request-87654321")
	clarifyTrace   = "trace-1"
	digestA        = leaf.Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	digestB        = leaf.Digest("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
)

func clarificationInput(t *testing.T, id, action string, record l1.RequestClarificationRecord) l1.JournalInput {
	t.Helper()
	payload, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return l1.JournalInput{
		ID: id, TraceID: clarifyTrace, Actor: "system", ActionType: action, Payload: payload,
		Timestamp: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
	}
}

func heldRecord(request leaf.RequestID, digest leaf.Digest, round int) l1.RequestClarificationRecord {
	return l1.RequestClarificationRecord{
		RequestID: request, FileSHA256: digest, Round: round,
		Questions: []l0.ClarificationQuestion{
			{ID: "q1-1", Text: "Name the files.", Severity: schemas.RequestQualitySeverityMajor},
		},
	}
}

func clarificationState(t *testing.T, store *Store, request leaf.RequestID) (l1.RequestClarificationState, error) {
	t.Helper()
	var state l1.RequestClarificationState
	_, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		var readErr error
		state, readErr = tx.RequestClarification(request, clarifyTrace)
		return readErr
	})
	return state, err
}

func appendClarification(t *testing.T, store *Store, inputs ...l1.JournalInput) {
	t.Helper()
	if _, err := store.AppendInputs(context.Background(), inputs); err != nil {
		t.Fatal(err)
	}
}

func TestRequestClarificationState(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	held := heldRecord(clarifyRequest, digestA, 1)
	other := heldRecord(clarifyOther, digestB, 1)
	want := l1.RequestClarificationState{
		Digest: digestA, Outcome: l1.ClarificationHeld,
		Round: 1, Questions: held.Questions,
	}
	checkClarificationState(t, store, clarifyRequest, l1.RequestClarificationState{})
	appendClarification(t, store, clarificationInput(t, "row-1", l1.ActionRequestClarificationRequested, held),
		clarificationInput(t, "row-2", l1.ActionRequestClarificationRequested, other))
	checkClarificationState(t, store, clarifyRequest, want)
	appendClarification(t, store, clarificationInput(t, "row-3", l1.ActionRequestClarificationAnswered, held))
	want.AnsweredRounds++
	checkClarificationState(t, store, clarifyRequest, want)
	rejected := l1.RequestClarificationRecord{RequestID: clarifyRequest, FileSHA256: digestB, Round: 2}
	appendClarification(t, store, clarificationInput(t, "row-4", l1.ActionRequestQualityRejected, rejected))
	want = l1.RequestClarificationState{Digest: digestB, Outcome: l1.ClarificationRejected, Round: 2, AnsweredRounds: 1}
	checkClarificationState(t, store, clarifyRequest, want)
	appendClarification(t, store, clarificationInput(t, "row-5", l1.ActionRequestClarificationExhausted, rejected))
	want.Outcome = l1.ClarificationExhausted
	checkClarificationState(t, store, clarifyRequest, want)
	checkClarificationState(t, store, clarifyOther, l1.RequestClarificationState{
		Digest: digestB, Outcome: l1.ClarificationHeld, Round: 1, Questions: other.Questions,
	})
}

func checkClarificationState(t *testing.T, store *Store, request leaf.RequestID, want l1.RequestClarificationState) {
	t.Helper()
	got, err := clarificationState(t, store, request)
	if err != nil || !reflect.DeepEqual(want, got) {
		t.Fatalf("request %s: got %+v, %v; want %+v", request, got, err, want)
	}
}

func TestRequestClarificationIsScopedToTrace(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	held := heldRecord(clarifyRequest, digestA, 2)
	appendClarification(t, store, clarificationInput(t, "row-1", l1.ActionRequestClarificationRequested, held))
	exhausted := l1.RequestClarificationRecord{RequestID: clarifyRequest, FileSHA256: digestB, Round: 1}
	reused := clarificationInput(t, "row-2", l1.ActionRequestClarificationExhausted, exhausted)
	reused.TraceID = "trace-2"
	appendClarification(t, store, reused)
	checkClarificationState(t, store, clarifyRequest, l1.RequestClarificationState{
		Digest: digestA, Outcome: l1.ClarificationHeld, Round: 2, Questions: held.Questions,
	})
	var other l1.RequestClarificationState
	if _, err := store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		var readErr error
		other, readErr = tx.RequestClarification(clarifyRequest, "trace-2")
		return readErr
	}); err != nil || other.Outcome != l1.ClarificationExhausted || other.Digest != digestB {
		t.Fatalf("trace-2 state %+v: %v", other, err)
	}
}

func TestRequestClarificationStateRejectsMalformedRows(t *testing.T) {
	for name, payload := range map[string]string{
		"round type":     `{"request_id":"request-12345678","file_sha256":"` + string(digestA) + `","round":"1"}`,
		"missing digest": `{"request_id":"request-12345678","round":1,"questions":[]}`,
		"zero round":     `{"request_id":"request-12345678","file_sha256":"` + string(digestA) + `","round":0}`,
		"held, no ask":   `{"request_id":"request-12345678","file_sha256":"` + string(digestA) + `","round":1}`,
		"bad severity": `{"request_id":"request-12345678","file_sha256":"` + string(digestA) + `","round":1,` +
			`"questions":[{"id":"q1-1","text":"x","severity":"fatal"}]}`,
		"bad digest": `{"request_id":"request-12345678","file_sha256":"x","round":1,"questions":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			store := openCreated(t)
			if err := store.EnsureSchema(context.Background()); err != nil {
				t.Fatal(err)
			}
			row := clarificationInput(t, "row-1", l1.ActionRequestClarificationRequested,
				l1.RequestClarificationRecord{})
			row.Payload = []byte(payload)
			appendClarification(t, store, row)
			if state, err := clarificationState(t, store, clarifyRequest); err == nil {
				t.Fatalf("malformed payload gave %+v", state)
			}
		})
	}
}

func TestRequestClarificationRejectsUnreadablePayload(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	appendClarification(t, store, clarificationInput(t, "row-1", l1.ActionRequestClarificationRequested,
		heldRecord(clarifyRequest, digestA, 1)))
	const damage = "UPDATE activity SET payload = ? WHERE id = ?"
	if _, err := store.db.ExecContext(t.Context(), damage, "{", "row-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := clarificationState(t, store, clarifyRequest); err == nil {
		t.Fatal("invalid JSON returned an empty state")
	}
}
