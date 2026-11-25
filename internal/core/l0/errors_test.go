package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

type cancelCase struct {
	RequestID string             `json:"request_id"`
	Status    leaf.RequestStatus `json:"status"`
	Name      string             `json:"name"`
	Message   string             `json:"message"`
}

type namedRequestError struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
	Message   string `json:"message"`
}

type errorKindsReference struct {
	CancelNotAllowed []cancelCase      `json:"cancel_not_allowed"`
	NotFound         namedRequestError `json:"not_found"`
	StatusInvalid    namedRequestError `json:"status_invalid"`
	IDError          struct {
		Name    string   `json:"name"`
		Message string   `json:"message"`
		Matches []string `json:"matches"`
	} `json:"id_error"`
	Kinds struct {
		ContextWithCause    json.RawMessage `json:"context_error_with_cause"`
		ContextWithoutCause json.RawMessage `json:"context_error_without_cause"`
		SafeError           struct {
			JSON    json.RawMessage `json:"json"`
			Text    string          `json:"text"`
			Message string          `json:"message"`
		} `json:"safe_error"`
		ContextBudget struct {
			Name            string         `json:"name"`
			Message         string         `json:"message"`
			Model           string         `json:"model"`
			ContextWindow   int            `json:"context_window"`
			EstimatedTokens int            `json:"estimated_tokens"`
			Breakdown       map[string]int `json:"section_breakdown"`
		} `json:"context_budget"`
		IDErrorName      string `json:"request_id_error_name"`
		NotFoundName     string `json:"request_not_found_name"`
		StatusInvalidNam string `json:"request_status_invalid_name"`
		CancelName       string `json:"cancel_not_allowed_name"`
	} `json:"kinds"`
}

func loadErrorsReference(t *testing.T) errorKindsReference {
	t.Helper()
	var ref errorKindsReference
	loadBehaviorFixture(t, "errors", &ref)
	return ref
}

func requireSameJSON(t *testing.T, got []byte, want json.RawMessage) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("decode got %s: %v", got, err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("decode want %s: %v", want, err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("JSON differs\n got: %s\nwant: %s", got, want)
	}
}

func TestErrorKindsMatchWithErrorsIsAndAs(t *testing.T) {
	ref := loadErrorsReference(t)
	for _, tc := range ref.CancelNotAllowed {
		err := error(&RequestCancelNotAllowedError{RequestID: tc.RequestID, Status: tc.Status})
		if err.Error() != tc.Message {
			t.Errorf("cancel message for %s: got %q, want %q", tc.Status, err.Error(), tc.Message)
		}
		wrapped := fmt.Errorf("outer: %w", err)
		var target *RequestCancelNotAllowedError
		if !errors.As(wrapped, &target) || target.Status != tc.Status || target.Name() != tc.Name {
			t.Errorf("errors.As failed for %s", tc.Status)
		}
		if !errors.Is(wrapped, &RequestCancelNotAllowedError{}) {
			t.Errorf("errors.Is failed for %s", tc.Status)
		}
	}
	notFound := fmt.Errorf("outer: %w", &RequestNotFoundError{RequestID: ref.NotFound.RequestID})
	if got := errors.Unwrap(notFound).Error(); got != ref.NotFound.Message {
		t.Errorf("not found message: got %q, want %q", got, ref.NotFound.Message)
	}
	invalid := &RequestStatusInvalidError{RequestID: ref.StatusInvalid.RequestID}
	if invalid.Error() != ref.StatusInvalid.Message || invalid.Name() != ref.Kinds.StatusInvalidNam {
		t.Errorf("status invalid: got %q %q", invalid.Error(), invalid.Name())
	}
	idErr := &RequestIDError{Message: ref.IDError.Message, Matches: ref.IDError.Matches}
	if idErr.Error() != ref.IDError.Message || idErr.Name() != ref.Kinds.IDErrorName {
		t.Errorf("id error: got %q %q", idErr.Error(), idErr.Name())
	}
}

func TestErrorKindsAreDistinct(t *testing.T) {
	ref := loadErrorsReference(t)
	notFound := error(&RequestNotFoundError{RequestID: "r"})
	if errors.Is(notFound, &RequestIDError{}) || errors.Is(notFound, &RequestStatusInvalidError{}) {
		t.Fatal("a request not found error matched another kind")
	}
	if _, ok := errors.AsType[*RequestCancelNotAllowedError](notFound); ok {
		t.Fatal("errors.As matched a different kind")
	}
	if got := (&RequestNotFoundError{}).Name(); got != ref.Kinds.NotFoundName {
		t.Fatalf("kind name: got %q, want %q", got, ref.Kinds.NotFoundName)
	}
	if got := (&RequestCancelNotAllowedError{}).Name(); got != ref.Kinds.CancelName {
		t.Fatalf("kind name: got %q, want %q", got, ref.Kinds.CancelName)
	}
}

func TestContextErrorKeepsContextAndCause(t *testing.T) {
	ref := loadErrorsReference(t)
	cause := errors.New("disk full")
	context := map[string]json.RawMessage{
		"path": json.RawMessage(`"a.txt"`), "attempt": json.RawMessage(`2`),
		"retry": json.RawMessage(`true`), "note": json.RawMessage(`null`),
	}
	withCause := NewContextError("write failed", context, cause)
	context["path"] = json.RawMessage(`"changed"`)
	if string(withCause.Context["path"]) != `"a.txt"` {
		t.Fatal("the context was not copied defensively")
	}
	if !errors.Is(fmt.Errorf("outer: %w", withCause), cause) {
		t.Fatal("the cause is not reachable with errors.Is")
	}
	encoded, err := json.Marshal(withCause)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	requireSameJSON(t, encoded, ref.Kinds.ContextWithCause)
	plain, err := json.Marshal(NewContextError("plain", nil, nil))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	requireSameJSON(t, plain, ref.Kinds.ContextWithoutCause)
}

func TestSafeErrorHidesInternalDetails(t *testing.T) {
	ref := loadErrorsReference(t)
	internal := errors.New("secret stack detail")
	safe := NewSafeError("Something went wrong", "E_SAFE", internal)
	if safe.Error() != ref.Kinds.SafeError.Message {
		t.Fatalf("message: got %q", safe.Error())
	}
	if got := safe.String(); got != ref.Kinds.SafeError.Text {
		t.Fatalf("string: got %q, want %q", got, ref.Kinds.SafeError.Text)
	}
	encoded, err := json.Marshal(safe)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	requireSameJSON(t, encoded, ref.Kinds.SafeError.JSON)
	if errors.Is(safe, internal) {
		t.Fatal("the internal error leaked through Unwrap")
	}
	details, ok := safe.InternalDetails()
	if !ok || details.InternalMessage != "secret stack detail" || details.ErrorCode != "E_SAFE" {
		t.Fatalf("internal details: %+v %v", details, ok)
	}
	if _, ok := NewSafeError("m", "c", nil).InternalDetails(); ok {
		t.Fatal("details exist without an internal error")
	}
}

func TestContextBudgetExceededErrorCarriesTheBreakdown(t *testing.T) {
	want := loadErrorsReference(t).Kinds.ContextBudget
	err := error(&ContextBudgetExceededError{
		Message: want.Message, Model: want.Model, ContextWindow: want.ContextWindow,
		EstimatedTokens: want.EstimatedTokens, SectionBreakdown: want.Breakdown,
	})
	var target *ContextBudgetExceededError
	if !errors.As(fmt.Errorf("outer: %w", err), &target) {
		t.Fatal("errors.As failed")
	}
	if target.Error() != want.Message || target.Name() != want.Name || target.EstimatedTokens != want.EstimatedTokens {
		t.Fatalf("unexpected error: %+v", target)
	}
}
