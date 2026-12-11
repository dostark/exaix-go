package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	clarifyOwnerUID = 1000
	otherRequestID  = "request-87654321"
	requestSuffix   = ".md"
)

// clarifyFiles is a mutable request store that also replaces files by digest.
type clarifyFiles struct {
	mu         sync.Mutex
	files      map[string][]byte
	replaceErr error
	replaced   int
}

func newClarifyFiles() *clarifyFiles { return &clarifyFiles{files: map[string][]byte{}} }

func (f *clarifyFiles) set(data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[gateFile] = bytes.Clone(data)
}

// putOther writes a second request, never assessed, under the name request-87654321.
func (f *clarifyFiles) putOther() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[otherRequestID+requestSuffix] = []byte(controllerRequest)
}

func (f *clarifyFiles) remove() {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, gateFile)
}

func (f *clarifyFiles) get() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Clone(f.files[gateFile])
}

func (f *clarifyFiles) ReadRequestFile(_ context.Context, name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return bytes.Clone(data), nil
}

func (*clarifyFiles) ListRequestFiles(context.Context) ([]string, error) { return nil, nil }

func (f *clarifyFiles) ReplaceRequestFile(_ context.Context, name string, data []byte, expected leaf.Digest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.replaceErr != nil {
		return f.replaceErr
	}
	sum := sha256.Sum256(f.files[name])
	if leaf.Digest(hex.EncodeToString(sum[:])) != expected {
		return daemon.ErrRequestFileChanged
	}
	f.files[name] = bytes.Clone(data)
	f.replaced++
	return nil
}

func (f *clarifyFiles) replacedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.replaced
}

func answer(id, text string) []daemon.ClarifyAnswer {
	return []daemon.ClarifyAnswer{{QuestionID: id, Text: text}}
}

// heldFixture returns a fixture whose request is held in round 1.
func heldFixture(t *testing.T) *intakeFixture {
	t.Helper()
	f := newIntakeFixture()
	f.files = newClarifyFiles()
	requireGateRows(t, f.detect(t, vagueBody), daemon.EventRequestQualityAssessed,
		l1.ActionRequestClarificationRequested)
	return f
}

type clarifyRefusal struct {
	name, reason string
	req          daemon.ControlRequest
	setup        func(*intakeFixture)
	noRequestID  bool
}

func clarifyRefusals() []clarifyRefusal {
	long := strings.Repeat("a", daemon.MaxClarificationAnswerBytes+1)
	refusals := []clarifyRefusal{}
	for _, id := range []string{"../x", "/tmp/x", `a\b`, ""} {
		refusals = append(refusals, clarifyRefusal{
			name: "request id " + id, reason: "request_id_invalid", noRequestID: true,
			req: daemon.ControlRequest{RequestID: id, Answers: answer("q1-1", "x")},
		})
	}
	held := func(answers []daemon.ClarifyAnswer) daemon.ControlRequest {
		return daemon.ControlRequest{RequestID: gateRequestID, Answers: answers}
	}
	return append(refusals,
		clarifyRefusal{
			name: "not held", reason: "not_held", setup: func(f *intakeFixture) { f.files.putOther() },
			req: daemon.ControlRequest{RequestID: otherRequestID, Answers: answer("q1-1", "x")},
		},
		clarifyRefusal{
			name: "unparseable file", reason: "request_missing", req: held(answer("q1-1", "x")),
			setup: func(f *intakeFixture) { f.files.set([]byte("no front matter\n")) },
		},
		clarifyRefusal{name: "unknown question", reason: "unknown_question", req: held(answer("q9-9", "x"))},
		clarifyRefusal{name: "oversized answer", reason: "answer_invalid", req: held(answer("q1-1", long))},
		clarifyRefusal{name: "multi-line answer", reason: "answer_invalid", req: held(answer("q1-1", "a\nb"))},
		clarifyRefusal{name: "carriage return", reason: "answer_invalid", req: held(answer("q1-1", "a\rb"))},
		clarifyRefusal{name: "invalid UTF-8", reason: "answer_invalid", req: held(answer("q1-1", "a\xffb"))},
		clarifyRefusal{name: "repeated question", reason: "answer_invalid", req: held(append(
			answer("q1-1", "a"), answer("q1-1", "b")...))},
		clarifyRefusal{
			name: "deleted file", reason: "request_missing", req: held(answer("q1-1", "x")),
			setup: func(f *intakeFixture) { f.files.remove() },
		},
		clarifyRefusal{
			name: "foreign peer", reason: "peer_refused", req: daemon.ControlRequest{
				RequestID: gateRequestID, Answers: answer("q1-1", "x"),
				Peer: daemon.PeerIdentity{UID: clarifyOwnerUID + 1},
			},
		},
		clarifyRefusal{
			name: "changed file", reason: "stale_round", req: held(answer("q1-1", "x")),
			setup: func(f *intakeFixture) { f.files.set(append(f.files.get(), '\n')) },
		},
		clarifyRefusal{
			name: "replace race", reason: "stale_round", req: held(answer("q1-1", "x")),
			setup: func(f *intakeFixture) { f.files.replaceErr = daemon.ErrRequestFileChanged },
		},
		clarifyRefusal{
			name: "write failure", reason: "request_unwritable", req: held(answer("q1-1", "x")),
			setup: func(f *intakeFixture) { f.files.replaceErr = daemon.ErrRequestWriteFailed },
		},
	)
}

func TestClarifyRefusals(t *testing.T) {
	for _, tc := range clarifyRefusals() {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkClarifyRefusal(t, tc) })
		})
	}
	t.Run("answer after admission", func(t *testing.T) {
		synctest.Test(t, checkAnswerAfterAdmission)
	})
	t.Run("no replacer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newIntakeFixture()
			resp, rows := f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID, Answers: answer("q1-1", "x")})
			if resp.OK || resp.Reason != daemon.ControlReasonBadRequest || len(rows) != 0 {
				t.Fatalf("response %+v rows %v", resp, gateActions(rows))
			}
		})
	})
}

// checkAnswerAfterAdmission answers round 1 of an admitted request again: the answer names the answered
// round with stale_round, also when the held bytes are restored so that the digest matches, and a listing
// gives not_held.
func checkAnswerAfterAdmission(t *testing.T) {
	f := heldFixture(t)
	held := f.files.get()
	if resp, _ := f.clarify(t, daemon.ControlRequest{
		RequestID: gateRequestID, Answers: answer("q1-1", clearBody),
	}); !resp.OK {
		t.Fatalf("answer %+v", resp)
	}
	f.redetect(t)
	if len(f.journal.events) != 1 {
		t.Fatalf("answered request was not admitted: %s", f.logs.String())
	}
	admitted := f.files.get()
	resp, rows := f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID, Answers: answer("q1-1", "x")})
	if resp.Reason != "stale_round" {
		t.Fatalf("answer after admission %+v", resp)
	}
	requireGateRows(t, rows, daemon.EventRequestClarificationRefused)
	if resp, rows = f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID}); resp.Reason != "not_held" ||
		len(rows) != 0 {
		t.Fatalf("listing after admission %+v rows %v", resp, gateActions(rows))
	}
	if !bytes.Equal(admitted, f.files.get()) || len(f.journal.events) != 1 {
		t.Fatal("clarify after admission changed the request or the run")
	}
	f.files.set(held)
	resp, rows = f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID, Answers: answer("q1-1", "x")})
	if resp.Reason != "stale_round" || f.files.replacedCount() != 1 || !bytes.Equal(held, f.files.get()) {
		t.Fatalf("answer to the answered round with the held bytes %+v, replaced %d", resp, f.files.replacedCount())
	}
	requireGateRows(t, rows, daemon.EventRequestClarificationRefused)
}

func checkClarifyRefusal(t *testing.T, tc clarifyRefusal) {
	t.Helper()
	f := heldFixture(t)
	if tc.setup != nil {
		tc.setup(f)
	}
	before := f.files.get()
	f.logs.Reset()
	resp, rows := f.clarify(t, tc.req)
	if resp.OK || resp.Reason != tc.reason {
		t.Fatalf("response %+v, want %s", resp, tc.reason)
	}
	requireGateRows(t, rows, daemon.EventRequestClarificationRefused)
	assertRefusedRow(t, rows[0], tc.reason, tc.noRequestID)
	assertRefusedLog(t, f.logs.Bytes(), tc.reason, tc.noRequestID)
	if f.files.replacedCount() != 0 || !bytes.Equal(before, f.files.get()) {
		t.Fatal("refusal wrote the request file")
	}
	assertNoHostPath(t, resp, f.logs.String())
}

func assertRefusedRow(t *testing.T, row l1.JournalInput, reason string, noRequestID bool) {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(row.Payload, &payload); err != nil || payload["reason"] != reason {
		t.Fatalf("refused row %s: %v", row.Payload, err)
	}
	if _, has := payload["request_id"]; has == noRequestID {
		t.Fatalf("refused row %s: request_id present = %t", row.Payload, has)
	}
}

func assertRefusedLog(t *testing.T, logs []byte, reason string, noRequestID bool) {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal(logs, &record); err != nil || record["msg"] != "request.clarify.refused" ||
		record["reason"] != reason {
		t.Fatalf("log %s: %v", logs, err)
	}
	if _, has := record["request_id"]; has == noRequestID {
		t.Fatalf("log %s: request_id present = %t", logs, has)
	}
}

func assertNoHostPath(t *testing.T, resp daemon.ControlResponse, logs string) {
	t.Helper()
	encoded, err := daemon.EncodeControlResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{string(encoded), logs} {
		if strings.Contains(text, "/tmp") || strings.Contains(text, "../") {
			t.Fatalf("output names a path: %s", text)
		}
	}
}

func TestClarifyListsOpenQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := heldFixture(t)
		before := f.files.get()
		resp, rows := f.clarify(t, daemon.ControlRequest{RequestID: gateRequestID})
		if !resp.OK || resp.Round != 1 || len(resp.Questions) == 0 || resp.Questions[0].ID != "q1-1" ||
			resp.Questions[0].Text == "" || resp.Questions[0].Severity == "" {
			t.Fatalf("listing %+v", resp)
		}
		if len(rows) != 0 || f.files.replacedCount() != 0 || !bytes.Equal(before, f.files.get()) {
			t.Fatalf("listing wrote rows %v or the file", gateActions(rows))
		}
		f.logs.Reset()
		f.files.putOther()
		resp, rows = f.clarify(t, daemon.ControlRequest{RequestID: otherRequestID})
		if resp.OK || resp.Reason != "not_held" || len(rows) != 0 {
			t.Fatalf("not held listing %+v rows %v", resp, gateActions(rows))
		}
		assertRefusedLog(t, f.logs.Bytes(), "not_held", false)
	})
}
