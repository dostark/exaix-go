package schemas

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const validPinJSON = `{"name":"code-review","revision_id":"123e4567-e89b-42d3-a456-426614174000",` +
	`"content_sha256":"` + validSHA256 + `","root_kind":"blueprint","source_path":"skills/code-review",` +
	`"portal":null,"match_source":"matched","confidence":0.5,"matched_task_types":["feature"],` +
	`"required":false,"render_mode":"full","content_included":true}`

const validSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func decodeNamed(t *testing.T, schema, raw string) (any, error) {
	t.Helper()
	decoder, ok := Decoders()[schema]
	if !ok {
		t.Fatalf("decoder %q is not registered", schema)
	}
	return decoder([]byte(raw), DefaultLimits())
}

func assertRejected(t *testing.T, schema, raw, want string) {
	t.Helper()
	_, err := decodeNamed(t, schema, raw)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s %s: error = %v, want mention of %q", schema, raw, err, want)
	}
}

func TestSkillFrontmatterDecoder(t *testing.T) {
	t.Parallel()
	const schema = "skill_folder.SkillFrontmatterSchema"

	got, err := decodeAs[SkillFrontmatter](t, schema,
		`{"name":"code-review","description":"Reviews code","license":"MIT","metadata":{"a":"b"},"allowed-tools":`+
			`["Read"]}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	fm := got
	if fm.Name != "code-review" || fm.Description != "Reviews code" || fm.License != Set("MIT") ||
		fm.Metadata["a"] != "b" || !slices.Equal(fm.AllowedTools, []string{"Read"}) {
		t.Errorf("frontmatter = %+v", fm)
	}
	assertRejected(t, schema, `{"name":"Code_Review","description":"x"}`, "name")
	assertRejected(t, schema, `{"name":"a","description":""}`, "description")
	assertRejected(t, schema, `{"name":"a","description":"`+strings.Repeat("x", 1025)+`"}`, "description")
	assertRejected(
		t, schema, `{"name":"a","description":"x","compatibility":"`+strings.Repeat("x", 501)+`"}`, "compatibility",
	)
	assertRejected(t, schema, `{"name":"a","description":"x","metadata":{"a":1}}`, "metadata.a")
	assertRejected(t, schema, `{"name":"a","description":"x","bogus":1}`, "unrecognized")
	assertRejected(t, schema, `{"name":"`+strings.Repeat("a", 65)+`","description":"x"}`, "name")
}

func TestSkillSidecarDecoder(t *testing.T) {
	t.Parallel()
	const schema = "skill_folder.SkillSidecarSchema"

	got, err := decodeAs[SkillSidecar](t, schema, `{"title":"T","status":"active","triggers":{"keywords":["k"]},`+
		`"quality_criteria":[{"name":"n"}],"effort":"high","thinking":true,"tools":["read_file"],`+
		`"applies_to":{"flows":["f"]},"related_skills":["other-skill"],"critical":true}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	sc := got
	if sc.Status.Value != leaf.SkillStatusActive || len(sc.QualityCriteria.Value) != 1 ||
		sc.QualityCriteria.Value[0].Name != "n" || sc.QualityCriteria.Value[0].Weight != 50 || sc.Title != Set("T") ||
		sc.Thinking != Set(true) || sc.Critical != Set(true) || sc.Effort != Set(EffortTier("high")) ||
		!slices.Equal(sc.Tools.Value, []leaf.ToolName{"read_file"}) ||
		!slices.Equal(sc.RelatedSkills.Value, []string{"other-skill"}) ||
		!slices.Equal(sc.Triggers.Value.Keywords.Value, []string{"k"}) {
		t.Errorf("sidecar = %+v", sc)
	}
	if got := sc.AppliesTo.Value.Agents; len(got) != 1 || got[0] != "*" {
		t.Errorf("applies_to agents default = %v", got)
	}
	assertRejected(t, schema, `{"title":""}`, "title")
	assertRejected(t, schema, `{"status":"gone"}`, "status")
	assertRejected(t, schema, `{"effort":"extreme"}`, "effort")
	assertRejected(t, schema, `{"related_skills":["Bad Name"]}`, "related_skills[0]")
	assertRejected(t, schema, `{"applies_to":{"extra":1}}`, "unrecognized")
	assertRejected(t, schema, `{"quality_criteria":[{"name":"n","weight":101}]}`, "weight")
	assertRejected(t, schema, `{"unknown":1}`, "unrecognized")
}

func TestSkillAuthoringDecoders(t *testing.T) {
	t.Parallel()
	const create, update = "skill_folder.SkillAuthoringSchema", "skill_folder.SkillAuthoringUpdateSchema"

	created, err := decodeAs[SkillAuthoring](t, create, `{"name":"a-b","description":"d","instructions":"do"}`)
	if err != nil || !reflect.DeepEqual(created, SkillAuthoring{Name: "a-b", Description: "d", Instructions: "do"}) {
		t.Fatalf("skill create = %+v, error %v", created, err)
	}
	assertRejected(t, create, `{"name":"a-b","description":"d"}`, "instructions")
	assertRejected(t, create, `{"name":"a-b","description":"d","instructions":""}`, "instructions")
	assertRejected(t, create, `{"description":"d","instructions":"x"}`, "name")

	got, err := decodeAs[SkillAuthoringUpdate](t, update, `{"description":"new"}`)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if got.Description != Set("new") {
		t.Errorf("update lost description: %+v", got)
	}
	empty, err := decodeAs[SkillAuthoringUpdate](t, update, `{}`)
	if err != nil || !reflect.DeepEqual(empty, SkillAuthoringUpdate{}) {
		t.Errorf("empty update = %+v, error %v", empty, err)
	}
	assertRejected(t, update, `{"name":"a"}`, "unrecognized")
	assertRejected(t, update, `{"description":""}`, "description")
}

func TestSkillToolListDecoder(t *testing.T) {
	t.Parallel()
	const schema = "skill_folder.SkillToolListSchema"
	want := []leaf.ToolName{"read_file", "search_text"}
	got, err := decodeAs[[]leaf.ToolName](t, schema, `["read_file","search_text"]`)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("tool list = %v, want %v, error %v", got, want, err)
	}
	assertRejected(t, schema, `["not_a_tool"]`, "[0]")
	assertRejected(t, schema, `"read_file"`, "expected")
}

func TestSkillPinDecoders(t *testing.T) {
	t.Parallel()
	const pin, vector = "skill_pin.SkillPinSchema", "skill_pin.SkillPinVectorSchema"

	got, err := decodeAs[SkillPin](t, pin, validPinJSON)
	if err != nil {
		t.Fatalf("pin: %v", err)
	}
	if p := got; !p.Portal.IsNull() || p.Confidence != 0.5 || p.MatchSource != leaf.SkillMatchMatched {
		t.Errorf("pin = %+v", p)
	}
	assertRejected(t, pin, strings.Replace(validPinJSON, `"portal":null`, `"portal":"-bad"`, 1), "portal")
	assertRejected(t, pin, strings.Replace(validPinJSON, `"confidence":0.5`, `"confidence":1.5`, 1), "confidence")
	assertRejected(
		t,
		pin,
		strings.Replace(validPinJSON, `"matched_task_types":["feature"]`, `"matched_task_types":[""]`, 1),
		"matched_task_types[0]",
	)
	assertRejected(t, pin, strings.Replace(validPinJSON, `"required":false,`, "", 1), "required")
	assertRejected(
		t,
		pin,
		strings.Replace(validPinJSON, `"source_path":"skills/code-review"`, `"source_path":""`, 1),
		"source_path",
	)
	assertRejected(t, pin, strings.TrimSuffix(validPinJSON, "}")+`,"extra":1}`, "unrecognized")

	second := strings.Replace(validPinJSON, "code-review", "reporting", 1)
	pins, err := decodeAs[[]SkillPin](t, vector, "["+validPinJSON+","+second+"]")
	wantFirst := SkillPin{
		Name: "code-review", RevisionID: "123e4567-e89b-42d3-a456-426614174000",
		ContentSHA256: validSHA256, RootKind: "blueprint", SourcePath: "skills/code-review",
		Portal: Null[string](), MatchSource: "matched", Confidence: 0.5,
		MatchedTaskTypes: []string{"feature"}, RenderMode: "full", ContentIncluded: true,
	}
	wantSecond := wantFirst
	wantSecond.Name = "reporting"
	if err != nil || !reflect.DeepEqual(pins, []SkillPin{wantFirst, wantSecond}) {
		t.Fatalf("pin vector = %+v, error %v", pins, err)
	}
	assertRejected(t, vector, "["+validPinJSON+","+validPinJSON+"]", `[1].name`)
}

func TestRuntimeSkillDecoder(t *testing.T) {
	t.Parallel()
	const schema = "runtime_skill.RuntimeSkillSchema"

	base := `{"id":"123e4567-e89b-42d3-a456-426614174000","skill_id":"a-b","name":"a-b","title":"T","description":` +
		`"d",` +
		`"status":"active","source":"user","scope":"global","root_kind":"blueprint","path":"skills/a-b",` +
		`"content_sha256":"` + validSHA256 + `","triggers":{},"triggers_source":"authored","instructions":"i"`
	got, err := decodeAs[RuntimeSkill](t, schema, base+`}`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if s := got; s.References == nil || len(s.References) != 0 || s.TriggersSource != SkillTriggersSourceAuthored {
		t.Errorf("runtime skill = %+v", s)
	}
	want := got
	want.References = []SkillReference{{Path: "references/a-b.md", Content: "c", Linked: true}}
	withReference, err := decodeAs[RuntimeSkill](t, schema,
		base+`,"references":[{"path":"references/a-b.md","content":"c","linked":true}],"unknown":1}`)
	if err != nil || !reflect.DeepEqual(withReference, want) {
		t.Errorf("runtime skill with reference = %+v, error %v", withReference, err)
	}
	assertRejected(
		t, schema, base+`,"references":[{"path":"refs/a.md","content":"c","linked":true}]}`, "references[0].path",
	)
	assertRejected(
		t,
		schema,
		strings.Replace(base, `"triggers_source":"authored"`, `"triggers_source":"other"`, 1)+`}`,
		"triggers_source",
	)
	assertRejected(
		t,
		schema,
		strings.Replace(base, `"content_sha256":"`+validSHA256+`"`, `"content_sha256":"ABC"`, 1)+`}`,
		"content_sha256",
	)
	assertRejected(t, schema, strings.Replace(base, `"title":"T"`, `"title":""`, 1)+`}`, "title")
}

func TestSkillTriggersSourceDecoder(t *testing.T) {
	t.Parallel()
	const schema = "runtime_skill.SkillTriggersSourceSchema"
	for _, ok := range []string{`"authored"`, `"description"`} {
		got, err := decodeAs[SkillTriggersSource](t, schema, ok)
		if err != nil || string(got) != strings.Trim(ok, `"`) {
			t.Errorf("%s: got %q, error %v", ok, got, err)
		}
	}
	assertRejected(t, schema, `"other"`, "skill triggers source")
}

func TestDeclaredToolNameDecoder(t *testing.T) {
	t.Parallel()
	const schema = "tool_name.DeclaredToolNameSchema"

	for _, name := range []string{"read_file", "search_text", "git_commit"} {
		if got, err := decodeAs[leaf.ToolName](t, schema, `"`+name+`"`); err != nil || string(got) != name {
			t.Errorf("%s: got %q, error %v", name, got, err)
		}
	}
	for _, bad := range []string{`"READ_FILE"`, `"read file"`, `""`, `7`} {
		if _, err := decodeNamed(t, schema, bad); err == nil {
			t.Errorf("%s must be rejected", bad)
		}
	}
}
