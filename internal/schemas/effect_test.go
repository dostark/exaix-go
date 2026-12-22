package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func validEffectIntent() EffectIntent {
	return EffectIntent{
		EffectID:       leaf.EffectID("eff-1"),
		RunID:          leaf.RunID("run-1"),
		OperationID:    leaf.OperationID("op-1"),
		IdempotencyKey: "key-1",
		Kind:           leaf.EffectKindRefUpdate,
		Preconditions: []EffectPrecondition{
			{Name: "base_commit", Value: "aaaa"},
			{Name: "candidate_tree_oid", Value: "bbbb"},
			{Name: "expected_old_ref", Value: "0000"},
		},
		PinnedCommitDate: Set("2026-01-01T00:00:00Z"),
	}
}

func assertDecodedEffectIntent(t *testing.T, decoded, want EffectIntent) {
	t.Helper()
	if decoded.EffectID != want.EffectID || decoded.RunID != want.RunID ||
		decoded.OperationID != want.OperationID || decoded.IdempotencyKey != want.IdempotencyKey ||
		decoded.Kind != want.Kind {
		t.Errorf("decoded identity = %+v, want %+v", decoded, want)
	}
	if !slices.Equal(decoded.Preconditions, want.Preconditions) {
		t.Errorf("preconditions = %+v, want authored order %+v", decoded.Preconditions, want.Preconditions)
	}
}

func checkPinnedEffectIntent(t *testing.T) {
	t.Helper()
	intent := validEffectIntent()
	raw, err := EncodeEffectIntent(intent)
	if err != nil {
		t.Fatalf("EncodeEffectIntent: %v", err)
	}
	want := `{"schema_version":1,"effect_id":"eff-1","run_id":"run-1","operation_id":"op-1",` +
		`"idempotency_key":"key-1","kind":"ref_update","preconditions":[` +
		`{"name":"base_commit","value":"aaaa"},` +
		`{"name":"candidate_tree_oid","value":"bbbb"},` +
		`{"name":"expected_old_ref","value":"0000"}],` +
		`"pinned_commit_date":"2026-01-01T00:00:00Z"}`
	if string(raw) != want {
		t.Fatalf("EncodeEffectIntent = %s, want %s", raw, want)
	}
	again, err := EncodeEffectIntent(intent)
	if err != nil || string(again) != string(raw) {
		t.Errorf("second EncodeEffectIntent = %s, %v, want identical bytes", again, err)
	}
	decoded, err := DecodeEffectIntent(raw, DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeEffectIntent: %v", err)
	}
	assertDecodedEffectIntent(t, decoded, intent)
	if decoded.PinnedCommitDate != Set("2026-01-01T00:00:00Z") {
		t.Errorf("pinned date = %+v, want set", decoded.PinnedCommitDate)
	}
}

func checkUnpinnedEffectIntent(t *testing.T) {
	t.Helper()
	intent := validEffectIntent()
	intent.PinnedCommitDate = Absent[string]()
	raw, err := EncodeEffectIntent(intent)
	if err != nil {
		t.Fatalf("EncodeEffectIntent unpinned: %v", err)
	}
	if strings.Contains(string(raw), "pinned_commit_date") {
		t.Errorf("unpinned encoding carries pinned_commit_date: %s", raw)
	}
	decoded, err := DecodeEffectIntent(raw, DefaultLimits())
	if err != nil || decoded.PinnedCommitDate != Absent[string]() {
		t.Errorf("unpinned round trip = %+v, %v", decoded.PinnedCommitDate, err)
	}
}

func checkEmptyPreconditionsEffectIntent(t *testing.T) {
	t.Helper()
	intent := validEffectIntent()
	intent.Preconditions = nil
	raw, err := EncodeEffectIntent(intent)
	if err != nil {
		t.Fatalf("EncodeEffectIntent empty preconditions: %v", err)
	}
	if !strings.Contains(string(raw), `"preconditions":[]`) {
		t.Errorf("empty preconditions encoding = %s, want an empty array", raw)
	}
	decoded, err := DecodeEffectIntent(raw, DefaultLimits())
	if err != nil || len(decoded.Preconditions) != 0 {
		t.Errorf("empty preconditions round trip = %+v, %v", decoded.Preconditions, err)
	}
}

func TestEncodeEffectIntentRoundTrip(t *testing.T) {
	t.Parallel()

	t.Run("pinned canonical bytes and round trip", func(t *testing.T) {
		t.Parallel()
		checkPinnedEffectIntent(t)
	})
	t.Run("unpinned omits pinned date", func(t *testing.T) {
		t.Parallel()
		checkUnpinnedEffectIntent(t)
	})
	t.Run("empty preconditions encode array", func(t *testing.T) {
		t.Parallel()
		checkEmptyPreconditionsEffectIntent(t)
	})
}

func TestEncodeEffectIntentRefusesInvalidInput(t *testing.T) {
	t.Parallel()

	mutations := map[string]func(*EffectIntent){
		"missing effect id": func(intent *EffectIntent) { intent.EffectID = "" },
		"missing run id":    func(intent *EffectIntent) { intent.RunID = "" },
		"missing operation": func(intent *EffectIntent) { intent.OperationID = "" },
		"empty key":         func(intent *EffectIntent) { intent.IdempotencyKey = "" },
		"unknown kind":      func(intent *EffectIntent) { intent.Kind = leaf.EffectKind("teleport") },
		"invalid key utf8":  func(intent *EffectIntent) { intent.IdempotencyKey = "key-\xff" },
		"invalid value utf8": func(intent *EffectIntent) {
			intent.Preconditions[0].Value = "value-\xff"
		},
		"empty precondition name": func(intent *EffectIntent) {
			intent.Preconditions[0].Name = ""
		},
		"invalid pinned date": func(intent *EffectIntent) {
			intent.PinnedCommitDate = Set("not-a-date")
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			intent := validEffectIntent()
			mutate(&intent)
			if _, err := EncodeEffectIntent(intent); err == nil {
				t.Errorf("EncodeEffectIntent accepted %s", name)
			}
		})
	}
}
