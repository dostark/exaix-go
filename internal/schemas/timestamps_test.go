package schemas

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type datetimeForm struct {
	Input string `json:"input"`
	Valid bool   `json:"valid"`
}

// TestKeptDateTimeSyntaxAndPrecision compares the accepted date-time forms with the pinned decoder, then checks that a
// TOML date-time keeps the fractional seconds that the author wrote.
func TestKeptDateTimeSyntaxAndPrecision(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "datetime", "zod_datetime_forms.json"))
	if err != nil {
		t.Fatal(err)
	}
	var forms []datetimeForm
	if err := json.Unmarshal(raw, &forms); err != nil {
		t.Fatal(err)
	}
	if len(forms) == 0 {
		t.Fatal("no date-time forms loaded")
	}
	for _, form := range forms {
		t.Run(form.Input, func(t *testing.T) {
			t.Parallel()
			fields := map[string]Value{"at": {Kind: KindString, Text: form.Input}}
			got, issues := requireDateTime(fields, "at", Path{}, nil)
			if accepted := len(issues) == 0; accepted != form.Valid {
				t.Errorf("accepted = %v, want %v", accepted, form.Valid)
			}
			if form.Valid && got != form.Input {
				t.Errorf("accepted value %q changed to %q", form.Input, got)
			}
		})
	}
}

// TestKeptTomlDateTimePrecision checks that a TOML date-time keeps the fractional seconds that the author wrote and
// converts its offset to UTC.
func TestKeptTomlDateTimePrecision(t *testing.T) {
	t.Parallel()

	precision := map[string]string{
		"whole seconds":      "1979-05-27T07:32:00Z",
		"tenth of a second":  "1979-05-27T07:32:00.5Z",
		"microseconds":       "1979-05-27T07:32:00.999999Z",
		"nanoseconds":        "1979-05-27T07:32:00.123456789Z",
		"offset with a tail": "1979-05-27T07:32:00.25+01:00",
	}
	want := map[string]string{
		"whole seconds":      "1979-05-27T07:32:00Z",
		"tenth of a second":  "1979-05-27T07:32:00.5Z",
		"microseconds":       "1979-05-27T07:32:00.999999Z",
		"nanoseconds":        "1979-05-27T07:32:00.123456789Z",
		"offset with a tail": "1979-05-27T06:32:00.25Z",
	}
	for name, authored := range precision {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			val, err := DecodeTOML([]byte("a = "+authored+"\n"), DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			if got := val.Fields["a"]; got.Kind != KindDatetime || got.Text != want[name] {
				t.Errorf("decoded %s as %s %q, want datetime %q", authored, got.Kind, got.Text, want[name])
			}
		})
	}
}

// TestContextBudgetTimestampDeterminism checks that a decision without a timestamp stays without one, so identical
// bytes always decode to the same value. The consumer that records a decision supplies the time.
func TestContextBudgetTimestampDeterminism(t *testing.T) {
	t.Parallel()

	snapshot := strings.TrimSuffix(budgetSnapshotDoc, "}") +
		`,"decisions":[` + budgetDecisionDoc + `,` + authoredBudgetDecisionDoc() + `]}`
	first, err := decodeAs[ContextBudgetSnapshot](t, budgetSnapshotSchema, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Decisions) != 2 {
		t.Fatalf("decisions = %+v, want two", first.Decisions)
	}
	if omitted := first.Decisions[0].CreatedAt; !omitted.IsAbsent() {
		t.Errorf("an omitted createdAt decoded as %+v, want an absent field", omitted)
	}
	if authored := first.Decisions[1].CreatedAt; authored != Set(authoredBudgetTime) {
		t.Errorf("an authored createdAt decoded as %+v, want %q", authored, authoredBudgetTime)
	}
	for range repeatedDecodeCount {
		again, decodeErr := decodeAs[ContextBudgetSnapshot](t, budgetSnapshotSchema, snapshot)
		if decodeErr != nil || !reflect.DeepEqual(again, first) {
			t.Fatalf("identical bytes decoded to %+v, want %+v, error %v", again, first, decodeErr)
		}
	}
	alone, err := decodeAs[ContextBudgetDecision](t, budgetDecisionSchema, budgetDecisionDoc)
	if err != nil || !alone.CreatedAt.IsAbsent() {
		t.Errorf("a standalone decision without createdAt decoded as %+v, error %v", alone, err)
	}
}
