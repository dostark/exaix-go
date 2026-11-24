package schemas

import (
	"reflect"
	"testing"
)

func TestOmittedFieldDiffersFromZeroValue(t *testing.T) {
	t.Parallel()
	absent := Absent[int]()
	zero := Set(0)
	nullVal := Null[int]()

	if absent.IsSet() || absent.IsNull() {
		t.Fatalf("Absent: got set=%v null=%v, want false/false", absent.IsSet(), absent.IsNull())
	}
	if !zero.IsSet() || zero.Value != 0 {
		t.Fatalf("Set(0): got set=%v val=%d, want true/0", zero.IsSet(), zero.Value)
	}
	if !nullVal.IsNull() || nullVal.IsSet() {
		t.Fatalf("Null: got null=%v set=%v, want true/false", nullVal.IsNull(), nullVal.IsSet())
	}
	if absent == zero {
		t.Fatal("Absent[int]() equaled Set(0)")
	}
}

func TestDefaultHelperDistinguishesSuppliedEmptyBeforeRefinement(t *testing.T) {
	t.Parallel()
	const fallback = "senior-coder"
	gotAbsent := ApplyDefault(Absent[string](), fallback)
	if gotAbsent != fallback {
		t.Fatalf("ApplyDefault(Absent): got %q, want %q", gotAbsent, fallback)
	}
	gotEmpty := ApplyDefault(Set(""), fallback)
	if gotEmpty != "" {
		t.Fatalf("ApplyDefault(Set empty): got %q, want empty string", gotEmpty)
	}
	issues := ApplyRefines(gotEmpty, Path{KeySeg("agent_role")}, func(v string, p Path) []Issue {
		if v == "" {
			return []Issue{{Path: p, Code: IssueTooSmall, Message: "must not be empty"}}
		}
		return nil
	})
	if len(issues) != 1 || issues[0].Code != IssueTooSmall {
		t.Fatalf("expected validation failure on explicit empty string, got %+v", issues)
	}
}

func TestStrictModeRejectsUnknownKeyWithPath(t *testing.T) {
	t.Parallel()
	obj := map[string]Value{
		"known":   {Kind: KindString, Text: "ok"},
		"extra":   {Kind: KindInt, Number: "1"},
		"another": {Kind: KindNull},
	}
	_, issues := ValidateObjectKeys(obj, []string{"known"}, UnknownKeysStrict, Path{KeySeg("root")})
	if len(issues) != 1 {
		t.Fatalf("got %d issues, want 1: %+v", len(issues), issues)
	}
	if issues[0].Code != IssueUnrecognizedKeys {
		t.Fatalf("got code %q, want %q", issues[0].Code, IssueUnrecognizedKeys)
	}
	if got := issues[0].Path.String(); got != "root" {
		t.Fatalf("got path %q, want root", got)
	}
	if got := issues[0].Keys; !reflect.DeepEqual(got, []string{"another", "extra"}) {
		t.Fatalf("got unknown keys %v", got)
	}
}

func TestStripModeDropsUnknownKeysWithoutAnIssue(t *testing.T) {
	t.Parallel()
	obj := map[string]Value{
		"known": {Kind: KindString, Text: "ok"},
		"extra": {Kind: KindInt, Number: "1"},
	}
	kept, issues := ValidateObjectKeys(obj, []string{"known"}, UnknownKeysStrip, nil)
	if len(issues) != 0 {
		t.Fatalf("strip mode returned issues: %+v", issues)
	}
	if _, ok := kept["extra"]; ok {
		t.Fatal("strip mode kept unknown key")
	}
	if !reflect.DeepEqual(kept, map[string]Value{"known": {Kind: KindString, Text: "ok"}}) {
		t.Errorf("strip mode did not preserve the exact known value: %+v", kept)
	}
}

func TestRefineFailureReportsPathAndCode(t *testing.T) {
	t.Parallel()
	issues := ApplyRefines(-5, Path{KeySeg("items"), IndexSeg(2), KeySeg("count")}, func(v int, p Path) []Issue {
		if v < 0 {
			return []Issue{{Path: p, Code: IssueCustom, Message: "count must be non-negative"}}
		}
		return nil
	})
	if len(issues) != 1 {
		t.Fatalf("got %d issues, want 1", len(issues))
	}
	if issues[0].Code != IssueCustom || issues[0].Path.String() != "items[2].count" {
		t.Fatalf("got (%q, %q), want (%q, %q)", issues[0].Code, issues[0].Path.String(), IssueCustom, "items[2].count")
	}
}

func TestConfigDefaultDoesNotReplaceInvalidAuthoredValue(t *testing.T) {
	t.Parallel()
	const schema = "config.ConfigSchema"
	cfg := mustDecodeConfig(t, []byte("[system]"))
	if cfg.Health.PollIntervalMs != 60000 {
		t.Errorf("omitted poll interval = %d, want 60000", cfg.Health.PollIntervalMs)
	}
	assertValidationIssueAt(
		t, schema, "[system]\n[health]\npoll_interval_ms = 0", "health.poll_interval_ms", IssueTooSmall,
	)
}
