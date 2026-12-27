package l1_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func numberedSkills(count int) l1.ResolvedSkillsState {
	state := l1.ResolvedSkillsState{SchemaVersion: 1, Skills: []l1.ResolvedSkill{}}
	for index := range count {
		state.Skills = append(state.Skills, l1.ResolvedSkill{
			ID: fmt.Sprintf("skill-%d", index), SHA256: strings.Repeat("a", 64), Critical: index == 0,
		})
	}
	return state
}

func TestResolvedSkillsStateStrictDecode(t *testing.T) {
	t.Run("round trip", assertResolvedSkillsRoundTrip)
	t.Run("decode refusals", assertResolvedSkillsDecodeRefusals)
	t.Run("encode refusals", assertResolvedSkillsEncodeRefusals)
}

func assertResolvedSkillsRoundTrip(t *testing.T) {
	for count, want := range map[int]string{
		0: `{"schema_version":1,"skills":[]}`,
		2: `{"schema_version":1,"skills":[{"id":"skill-0","sha256":"` + strings.Repeat("a", 64) +
			`","critical":true},{"id":"skill-1","sha256":"` + strings.Repeat("a", 64) + `","critical":false}]}`,
		256: "",
	} {
		state := numberedSkills(count)
		raw, err := l1.EncodeResolvedSkillsState(state)
		if err != nil || (want != "" && string(raw) != want) {
			t.Fatalf("encode %d skills = %s, %v, want %s", count, raw, err, want)
		}
		if decoded, err := l1.DecodeResolvedSkillsState(raw); err != nil || !reflect.DeepEqual(decoded, state) {
			t.Fatalf("decode %d skills = %+v, %v", count, decoded, err)
		}
	}
	raw, err := l1.EncodeResolvedSkillsState(l1.ResolvedSkillsState{SchemaVersion: 1})
	if err != nil || string(raw) != `{"schema_version":1,"skills":[]}` {
		t.Fatalf("encode a nil list = %s, %v, want an empty list", raw, err)
	}
}

func assertResolvedSkillsDecodeRefusals(t *testing.T) {
	digest := strings.Repeat("a", 64)
	skill := func(id, sha string) string { return `{"id":"` + id + `","sha256":"` + sha + `","critical":false}` }
	list := func(skills ...string) string {
		return `{"schema_version":1,"skills":[` + strings.Join(skills, ",") + `]}`
	}
	many := make([]string, 0, 257)
	for index := range 257 {
		many = append(many, skill(fmt.Sprintf("skill-%d", index), digest))
	}
	if _, err := l1.DecodeResolvedSkillsState([]byte(list(skill(strings.Repeat("a", 128), digest)))); err != nil {
		t.Fatalf("an id of 128 bytes: %v", err)
	}
	for name, raw := range map[string]string{
		"empty":                  "",
		"null":                   "null",
		"no members":             "{}",
		"trailing data":          list() + "{}",
		"missing version":        `{"skills":[]}`,
		"other version":          `{"schema_version":2,"skills":[]}`,
		"missing skills":         `{"schema_version":1}`,
		"null skills":            `{"schema_version":1,"skills":null}`,
		"unknown member":         `{"schema_version":1,"skills":[],"extra":1}`,
		"duplicate member":       `{"schema_version":1,"skills":[],"skills":[]}`,
		"other case of a member": `{"Schema_version":1,"skills":[]}`,
		"null skill":             list("null"),
		"missing id":             list(`{"sha256":"` + digest + `","critical":false}`),
		"missing sha256":         list(`{"id":"a","critical":false}`),
		"missing critical":       list(`{"id":"a","sha256":"` + digest + `"}`),
		"null critical":          list(`{"id":"a","sha256":"` + digest + `","critical":null}`),
		"unknown skill member":   list(`{"id":"a","sha256":"` + digest + `","critical":false,"name":"a"}`),
		"duplicate skill member": list(`{"id":"a","id":"b","sha256":"` + digest + `","critical":false}`),
		"repeated id":            list(skill("a", digest), skill("a", strings.Repeat("b", 64))),
		"empty id":               list(skill("", digest)),
		"id of 129 bytes":        list(skill(strings.Repeat("a", 129), digest)),
		"id with invalid UTF-8":  list(skill("a\xff", digest)),
		"short digest":           list(skill("a", digest[1:])),
		"uppercase digest":       list(skill("a", strings.Repeat("A", 64))),
		"digest that is not hex": list(skill("a", strings.Repeat("g", 64))),
		"257 skills":             list(many...),
	} {
		if state, err := l1.DecodeResolvedSkillsState([]byte(raw)); err == nil {
			t.Errorf("%s: decoded %+v, want a refusal", name, state)
		}
	}
}

func assertResolvedSkillsEncodeRefusals(t *testing.T) {
	for name, edit := range map[string]func(*l1.ResolvedSkillsState){
		"other version":         func(s *l1.ResolvedSkillsState) { s.SchemaVersion = 0 },
		"empty id":              func(s *l1.ResolvedSkillsState) { s.Skills[0].ID = "" },
		"id with invalid UTF-8": func(s *l1.ResolvedSkillsState) { s.Skills[0].ID = "a\xff" },
		"no digest":             func(s *l1.ResolvedSkillsState) { s.Skills[0].SHA256 = "" },
		"repeated id":           func(s *l1.ResolvedSkillsState) { s.Skills[1].ID = s.Skills[0].ID },
		"257 skills":            func(s *l1.ResolvedSkillsState) { *s = numberedSkills(257) },
	} {
		state := numberedSkills(2)
		edit(&state)
		if raw, err := l1.EncodeResolvedSkillsState(state); err == nil {
			t.Errorf("%s: encoded %s, want a refusal", name, raw)
		}
	}
}
