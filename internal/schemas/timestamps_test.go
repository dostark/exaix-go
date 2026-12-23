package schemas

import (
	"encoding/json"
	"os"
	"path/filepath"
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
