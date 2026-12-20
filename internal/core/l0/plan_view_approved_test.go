package l0

import (
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

func parseOrderedTestDoc(t *testing.T, markdown string) (doc PlanFrontmatterOrdered, body string) {
	t.Helper()
	doc, body, err := ParsePlanFrontmatterOrdered([]byte(markdown))
	if err != nil {
		t.Fatalf("ParsePlanFrontmatterOrdered returned error: %v", err)
	}
	return doc, body
}

func findOrderedField(t *testing.T, fields []PlanFrontmatterOrderedField, key string) PlanFrontmatterOrderedValue {
	t.Helper()
	for _, field := range fields {
		if field.Key == key {
			return field.Value
		}
	}
	t.Fatalf("frontmatter has no key %q", key)
	return PlanFrontmatterOrderedValue{}
}

func assertOrderedKeys(t *testing.T, fields []PlanFrontmatterOrderedField, want []string) {
	t.Helper()
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, key := range want {
		if fields[index].Key != key {
			t.Errorf("field %d key = %q, want %q", index, fields[index].Key, key)
		}
	}
}

func assertOrderedValue(t *testing.T, path string, got, want PlanFrontmatterOrderedValue) {
	t.Helper()
	if got.Kind != want.Kind || got.Scalar != want.Scalar {
		t.Errorf("%s: got kind=%q scalar=%q, want kind=%q scalar=%q",
			path, got.Kind, got.Scalar, want.Kind, want.Scalar)
	}
	assertOrderedFields(t, path, got.Fields, want.Fields)
	if len(got.Items) != len(want.Items) {
		t.Errorf("%s: got %d items, want %d", path, len(got.Items), len(want.Items))
		return
	}
	for index := range want.Items {
		assertOrderedValue(t, path+"[]", got.Items[index], want.Items[index])
	}
}

func assertOrderedFields(
	t *testing.T, path string, got, want []PlanFrontmatterOrderedField,
) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: got %d fields, want %d", path, len(got), len(want))
		return
	}
	for index := range want {
		if got[index].Key != want[index].Key {
			t.Errorf("%s field %d: key = %q, want %q", path, index, got[index].Key, want[index].Key)
			continue
		}
		assertOrderedValue(t, path+"."+want[index].Key, got[index].Value, want[index].Value)
	}
}

func scalarValue(kind, scalar string) PlanFrontmatterOrderedValue {
	return PlanFrontmatterOrderedValue{Kind: kind, Scalar: scalar}
}

func mapValue(fields ...PlanFrontmatterOrderedField) PlanFrontmatterOrderedValue {
	return PlanFrontmatterOrderedValue{Kind: "map", Fields: fields}
}

func seqValue(items ...PlanFrontmatterOrderedValue) PlanFrontmatterOrderedValue {
	return PlanFrontmatterOrderedValue{Kind: "sequence", Items: items}
}

func field(key string, value PlanFrontmatterOrderedValue) PlanFrontmatterOrderedField {
	return PlanFrontmatterOrderedField{Key: key, Value: value}
}

func assertScalarField(t *testing.T, doc PlanFrontmatterOrdered, key, kind, scalar string) {
	t.Helper()
	got := findOrderedField(t, doc.Fields, key)
	if got.Kind != kind || got.Scalar != scalar {
		t.Errorf("%s = kind %q scalar %q, want kind %q scalar %q", key, got.Kind, got.Scalar, kind, scalar)
	}
}

func TestParsePlanFrontmatterOrdered(t *testing.T) {
	t.Parallel()
	t.Run("ordered typed values and body", func(t *testing.T) {
		t.Parallel()
		testOrderedTypedValuesAndBody(t)
	})
	t.Run("scalar coercion", func(t *testing.T) {
		t.Parallel()
		testOrderedScalarCoercion(t)
	})
	t.Run("block chomping and explicit indicators", func(t *testing.T) {
		t.Parallel()
		testOrderedBlockScalars(t)
	})
	t.Run("comments blank lines and body bytes", func(t *testing.T) {
		t.Parallel()
		testOrderedCommentsAndBody(t)
	})
}

func testOrderedTypedValuesAndBody(t *testing.T) {
	t.Helper()
	markdown := `---
trace_id: trace-1
request_id: request-1
status: review
created_at: 2026-12-10T10:00:00Z
tokens: 12
ratio: 1.5
flag: TRUE
empty: null
extra:
  nested: value
  items: [first, 2, false, null, {name: item}]
  blocks:
    - one
    - name: two
      flow: {x: 1, y: [2, 3]}
    - - a
      - b
---
# Plan

Body line.
`
	doc, body := parseOrderedTestDoc(t, markdown)
	assertOrderedKeys(t, doc.Fields, []string{
		"trace_id", "request_id", "status", "created_at", "tokens", "ratio", "flag", "empty", "extra",
	})
	want := []PlanFrontmatterOrderedField{
		field("trace_id", scalarValue("string", "trace-1")),
		field("request_id", scalarValue("string", "request-1")),
		field("status", scalarValue("string", "review")),
		field("created_at", scalarValue("timestamp", "2026-12-10T10:00:00.000Z")),
		field("tokens", scalarValue("int", "12")),
		field("ratio", scalarValue("float", "1.5")),
		field("flag", scalarValue("bool", "true")),
		field("empty", scalarValue("null", "null")),
		field("extra", mapValue(
			field("nested", scalarValue("string", "value")),
			field("items", seqValue(
				scalarValue("string", "first"),
				scalarValue("int", "2"),
				scalarValue("bool", "false"),
				scalarValue("null", "null"),
				mapValue(field("name", scalarValue("string", "item"))),
			)),
			field("blocks", seqValue(
				scalarValue("string", "one"),
				mapValue(
					field("name", scalarValue("string", "two")),
					field("flow", mapValue(
						field("x", scalarValue("int", "1")),
						field("y", seqValue(scalarValue("int", "2"), scalarValue("int", "3"))),
					)),
				),
				seqValue(scalarValue("string", "a"), scalarValue("string", "b")),
			)),
		)),
	}
	assertOrderedFields(t, "root", doc.Fields, want)
	if body != "# Plan\n\nBody line.\n" {
		t.Errorf("body = %q, want %q", body, "# Plan\n\nBody line.\n")
	}
}

func testOrderedScalarCoercion(t *testing.T) {
	t.Helper()
	cases := []struct {
		name   string
		input  string
		kind   string
		scalar string
	}{
		{"null lower", "null", "null", "null"},
		{"null title", "Null", "null", "null"},
		{"null upper", "NULL", "null", "null"},
		{"null tilde", "~", "null", "null"},
		{"bool true", "true", "bool", "true"},
		{"bool True", "True", "bool", "true"},
		{"bool TRUE", "TRUE", "bool", "true"},
		{"bool false", "false", "bool", "false"},
		{"bool False", "False", "bool", "false"},
		{"bool FALSE", "FALSE", "bool", "false"},
		{"hex int", "0x10", "int", "16"},
		{"negative hex int", "-0x10", "int", "-16"},
		{"binary int", "0b101", "int", "5"},
		{"octal int", "012", "int", "10"},
		{"underscored decimal int", "1_000", "int", "1000"},
		{"exponent float", "1e3", "float", "1000"},
		{"fraction exponent float", "1.5e2", "float", "150"},
		{"underscored fraction float", "1_0.5_0", "float", "10.5"},
		{"leading dot float", ".5", "float", "0.5"},
		{"trailing dot float", "5.", "float", "5"},
		{"invalid octal string", "08", "string", "08"},
		{"invalid octal string two", "019", "string", "019"},
		{"yes string", "yes", "string", "yes"},
		{"on string", "On", "string", "On"},
		{"0o string", "0o17", "string", "0o17"},
		{"inf string", ".inf", "string", ".inf"},
		{"nan string", ".nan", "string", ".nan"},
		{"timestamp Z", "2026-01-02T03:04:05Z", "timestamp", "2026-01-02T03:04:05.000Z"},
		{"timestamp t", "2026-01-02t03:04:05Z", "timestamp", "2026-01-02T03:04:05.000Z"},
		{"timestamp space", "2026-01-02 03:04:05Z", "timestamp", "2026-01-02T03:04:05.000Z"},
		{"timestamp fraction", "2026-01-02T03:04:05.123456Z", "timestamp", "2026-01-02T03:04:05.123Z"},
		{"timestamp offset", "2026-01-02T03:04:05+02:30", "timestamp", "2026-01-02T00:34:05.000Z"},
		{"timestamp negative offset", "2026-01-02T03:04:05-05:00", "timestamp", "2026-01-02T08:04:05.000Z"},
		{"timestamp date only", "2026-01-02", "timestamp", "2026-01-02T00:00:00.000Z"},
		{"timestamp space before zone", "2026-01-02T03:04:05 Z", "timestamp", "2026-01-02T03:04:05.000Z"},
		{"timestamp tab before zone", "2026-01-02T03:04:05\tZ", "timestamp", "2026-01-02T03:04:05.000Z"},
		{"timestamp lowercase z", "2026-01-02T03:04:05z", "string", "2026-01-02T03:04:05z"},
		{"quoted timestamp", "'2026-01-02T03:04:05Z'", "string", "2026-01-02T03:04:05Z"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			doc, _ := parseOrderedTestDoc(t, "---\na: "+test.input+"\n---\n")
			assertScalarField(t, doc, "a", test.kind, test.scalar)
		})
	}
}

func testOrderedBlockScalars(t *testing.T) {
	t.Helper()
	chomp := []struct {
		name     string
		markdown string
		want     string
	}{
		{"literal strip", "---\na: |-\n  x\n---\n", "x"},
		{"literal clip", "---\na: |\n  x\n---\n", "x\n"},
		{"literal keep", "---\na: |+\n  x\n\n\n---\n", "x\n\n"},
		{"literal strip blank", "---\na: |-\n  x\n\n---\n", "x"},
		{"folded clip", "---\na: >\n  one\n  two\n---\n", "one two\n"},
		{"folded strip blank", "---\na: >-\n  one\n\n  two\n---\n", "one\ntwo"},
		{"folded more indented", "---\na: >2-\n    lead\n  next\n---\n", "  lead\nnext"},
	}
	for _, test := range chomp {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			doc, _ := parseOrderedTestDoc(t, test.markdown)
			assertScalarField(t, doc, "a", "string", test.want)
		})
	}
	for indicator := 1; indicator <= 9; indicator++ {
		t.Run("indicator "+string(rune('0'+indicator)), func(t *testing.T) {
			t.Parallel()
			indent := strings.Repeat(" ", indicator)
			markdown := "---\na: |" + string(rune('0'+indicator)) + "\n" + indent + "x\n---\n"
			doc, _ := parseOrderedTestDoc(t, markdown)
			assertScalarField(t, doc, "a", "string", "x\n")
		})
	}
	doc, _ := parseOrderedTestDoc(t, "---\na: |2\n   lead\n  next\n---\n")
	assertScalarField(t, doc, "a", "string", " lead\nnext\n")
}

func testOrderedCommentsAndBody(t *testing.T) {
	t.Helper()
	markdown := "---\n# leading comment\na: 1 # trailing comment\n\n" +
		"b: 'a # b'\nc: \"x # y\" # tail\n---\n\n# Body\n"
	doc, body := parseOrderedTestDoc(t, markdown)
	assertOrderedKeys(t, doc.Fields, []string{"a", "b", "c"})
	assertScalarField(t, doc, "a", "int", "1")
	assertScalarField(t, doc, "b", "string", "a # b")
	assertScalarField(t, doc, "c", "string", "x # y")
	if body != "\n# Body\n" {
		t.Errorf("body = %q, want %q", body, "\n# Body\n")
	}
	docEOF, bodyEOF := parseOrderedTestDoc(t, "---\na: 1\n---")
	assertScalarField(t, docEOF, "a", "int", "1")
	if bodyEOF != "" {
		t.Errorf("EOF body = %q, want empty", bodyEOF)
	}
}

func TestParsePlanFrontmatterOrderedRejectsUnsupportedYAML(t *testing.T) {
	t.Parallel()
	oversized := "---\na: " + strings.Repeat("x", schemas.MaxDocumentBytes) + "\n---\n"
	limits := schemas.DefaultLimits()
	nesting := "---\na: " + strings.Repeat("[", limits.MaxNestingDepth+1) + "0" +
		strings.Repeat("]", limits.MaxNestingDepth+1) + "\n---\n"
	collection := "---\na: [" + strings.Repeat("0,", limits.MaxCollectionEntries) + "0]\n---\n"
	cases := []struct {
		name     string
		markdown string
	}{
		{"duplicate top-level key", "---\na: 1\na: 2\n---\n"},
		{"duplicate nested key", "---\nnested:\n  a: 1\n  a: 2\n---\n"},
		{"duplicate flow key", "---\nflow: {a: 1, a: 2}\n---\n"},
		{"unclosed quote", "---\na: 'unclosed\n---\n"},
		{"bad indentation", "---\na:\n  b: 1\n c: 2\n---\n"},
		{"explicit mapping pair", "---\na: b: c\n---\n"},
		{"unclosed flow", "---\na: [1, 2\n---\n"},
		{"top-level sequence", "---\n- item\n---\n"},
		{"anchor", "---\na: &anchor value\n---\n"},
		{"flow anchor", "---\na: [&anchor value]\n---\n"},
		{"alias", "---\na: *alias\n---\n"},
		{"tag", "---\na: !!str 1\n---\n"},
		{"unknown tag", "---\na: !custom value\n---\n"},
		{"explicit key", "---\n? key\n: value\n---\n"},
		{"merge key", "---\n<<: {a: 1}\n---\n"},
		{"flow merge key", "---\na: {<<: b}\n---\n"},
		{"document end marker", "---\na: 1\n...\n---\n"},
		{"directive", "---\n%YAML 1.2\na: 1\n---\n"},
		{"CRLF envelope", "---\r\na: 1\r\n---\r\nbody"},
		{"CRLF inside envelope", "---\na: 1\r\n---\nbody"},
		{"missing opening delimiter", "a: 1\n---\nbody"},
		{"missing closing delimiter", "---\na: 1\n"},
		{"closing marker trailing text", "---\na: 1\n---x\nbody"},
		{"oversized input", oversized},
		{"nesting overflow", nesting},
		{"collection overflow", collection},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			doc, body, err := ParsePlanFrontmatterOrdered([]byte(test.markdown))
			if err == nil {
				t.Fatalf("ParsePlanFrontmatterOrdered accepted %q", test.name)
			}
			if len(doc.Fields) != 0 || body != "" {
				t.Errorf("refusal returned partial result: fields=%d body=%q", len(doc.Fields), body)
			}
		})
	}
}

const approvedTestSubject = "uid:1000"

func approvedTestTime() time.Time {
	return time.Date(2026, 12, 20, 10, 30, 45, 123_000_000, time.UTC)
}

func TestRenderApprovedPlanViewIsDeterministic(t *testing.T) {
	t.Parallel()
	input := "---\ntrace_id: trace-1\nrequest_id: request-1\nstatus: review\n" +
		"created_at: '2026-12-10T10:00:00.000Z'\n---\n# Plan\n\nBody line.\n"
	want := "---\ntrace_id: trace-1\nrequest_id: request-1\nstatus: approved\n" +
		"created_at: '2026-12-10T10:00:00.000Z'\napproved_by: 'uid:1000'\n" +
		"approved_at: 2026-12-20T10:30:45.123Z\n---\n\n# Plan\n\nBody line.\n"
	at := approvedTestTime()
	first, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, at)
	if err != nil {
		t.Fatalf("RenderApprovedPlanView returned error: %v", err)
	}
	if string(first) != want {
		t.Fatalf("rendered bytes\n got  %q\n want %q", first, want)
	}
	second, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, at)
	if err != nil {
		t.Fatalf("second RenderApprovedPlanView returned error: %v", err)
	}
	if string(second) != string(first) {
		t.Errorf("second render differs from first render")
	}
	doc, _ := parseOrderedTestDoc(t, string(first))
	assertScalarField(t, doc, "status", "string", "approved")
	assertScalarField(t, doc, "approved_by", "string", approvedTestSubject)
	assertScalarField(t, doc, "approved_at", "timestamp", "2026-12-20T10:30:45.123Z")
}

func renderApprovedTestInput(t *testing.T, extra string) string {
	t.Helper()
	input := "---\nstatus: review\napproved_by: old\napproved_at: 2026-01-01T00:00:00.000Z\n" +
		extra + "\n---\nBODY"
	output, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, approvedTestTime())
	if err != nil {
		t.Fatalf("RenderApprovedPlanView returned error: %v", err)
	}
	return string(output)
}

func TestRenderApprovedPlanViewQuotingCases(t *testing.T) {
	t.Parallel()
	base := "---\nstatus: approved\napproved_by: 'uid:1000'\napproved_at: 2026-12-20T10:30:45.123Z\n"
	renderCase := func(t *testing.T, yamlLines, wantLines string) {
		t.Helper()
		got := renderApprovedTestInput(t, yamlLines)
		want := base + wantLines + "\n---\n\nBODY"
		if got != want {
			t.Errorf("rendered bytes\n got  %q\n want %q", got, want)
		}
	}

	t.Run("scalar kinds and quoting", func(t *testing.T) {
		t.Parallel()
		lines := strings.Join([]string{
			"null_val: null",
			"bool_val: FALSE",
			"int_val: 0x10",
			"float_val: 1.5e2",
			"timestamp_val: 2026-12-20T10:30:00+02:00",
			"quoted_timestamp: '2026-12-20T10:30:00.000Z'",
			"num_string: '123'",
			"ambiguous: 'yes'",
			"uid: 'uid:1000'",
			"quoted: '''quoted'''",
			"punct: '- item'",
			"lead: ' lead'",
			"trail: 'trail '",
			"inf: '.inf'",
			"nan: '.nan'",
		}, "\n")
		want := strings.Join([]string{
			"null_val: null",
			"bool_val: false",
			"int_val: 16",
			"float_val: 150",
			"timestamp_val: 2026-12-20T08:30:00.000Z",
			"quoted_timestamp: '2026-12-20T10:30:00.000Z'",
			"num_string: '123'",
			"ambiguous: 'yes'",
			"uid: 'uid:1000'",
			"quoted: '''quoted'''",
			"punct: '- item'",
			"lead: ' lead'",
			"trail: 'trail '",
			"inf: '.inf'",
			"nan: '.nan'",
		}, "\n")
		renderCase(t, lines, want)
	})

	t.Run("ambiguous and UTF-8 keys", func(t *testing.T) {
		t.Parallel()
		lines := strings.Join([]string{
			"'null': null-key",
			"'123': num-key",
			"'yes': yes-key",
			"a b: spaced-key",
			"'uid:1': colon-key",
			"日本語: 日本語の値",
		}, "\n")
		want := strings.Join([]string{
			"'null': null-key",
			"'123': num-key",
			"'yes': yes-key",
			"a b: spaced-key",
			"'uid:1': colon-key",
			"日本語: 日本語の値",
		}, "\n")
		renderCase(t, lines, want)
	})

	t.Run("block scalars", func(t *testing.T) {
		t.Parallel()
		lines := strings.Join([]string{
			`strip: "line1\nline2"`,
			`clip: "line1\nline2\n"`,
			`keep: "line1\nline2\n\n"`,
			`lead_strip: "  lead\nnext"`,
			`lead_clip: "  lead\nnext\n"`,
			`lead_keep: "  lead\nnext\n\n"`,
			`leading_blank: "\nline\n"`,
			`space_line: "a\n \nb"`,
		}, "\n")
		want := strings.Join([]string{
			"strip: |-",
			"  line1",
			"  line2",
			"clip: |",
			"  line1",
			"  line2",
			"keep: |+",
			"  line1",
			"  line2",
			"",
			"lead_strip: |2-",
			"    lead",
			"  next",
			"lead_clip: |2",
			"    lead",
			"  next",
			"lead_keep: |2+",
			"    lead",
			"  next",
			"",
			"leading_blank: |",
			"",
			"  line",
			"space_line: |-",
			"  a",
			"   ",
			"  b",
		}, "\n")
		renderCase(t, lines, want)
	})

	t.Run("nested collections and empty values", func(t *testing.T) {
		t.Parallel()
		lines := strings.Join([]string{
			"nested:",
			"  map:",
			"    key: value",
			"  seq:",
			"    - 1",
			"    - two",
			"    - name: item",
			"      tags: [a, b]",
			"    - - 1",
			"      - 2",
			"empty_map: {}",
			"empty_seq: []",
		}, "\n")
		want := strings.Join([]string{
			"nested:",
			"  map:",
			"    key: value",
			"  seq:",
			"    - 1",
			"    - two",
			"    - name: item",
			"      tags:",
			"        - a",
			"        - b",
			"    - - 1",
			"      - 2",
			"empty_map: {}",
			"empty_seq: []",
		}, "\n")
		renderCase(t, lines, want)
	})
}

func TestRenderApprovedPlanViewOverwrite(t *testing.T) {
	t.Parallel()
	t.Run("existing keys overwrite in place", func(t *testing.T) {
		t.Parallel()
		input := "---\nstatus: review\ntrace_id: trace-1\napproved_by: old-user\n" +
			"approved_at: '2026-01-01T00:00:00.000Z'\nrequest_id: request-1\n---\nbody"
		want := "---\nstatus: approved\ntrace_id: trace-1\napproved_by: 'uid:1000'\n" +
			"approved_at: 2026-12-20T10:30:45.123Z\nrequest_id: request-1\n---\n\nbody"
		got, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, approvedTestTime())
		if err != nil {
			t.Fatalf("RenderApprovedPlanView returned error: %v", err)
		}
		if string(got) != want {
			t.Errorf("rendered bytes\n got  %q\n want %q", got, want)
		}
	})

	t.Run("absent keys append in order", func(t *testing.T) {
		t.Parallel()
		input := "---\ntrace_id: trace-1\nrequest_id: request-1\n---\nbody"
		want := "---\ntrace_id: trace-1\nrequest_id: request-1\nstatus: approved\n" +
			"approved_by: 'uid:1000'\napproved_at: 2026-12-20T10:30:45.123Z\n---\n\nbody"
		got, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, approvedTestTime())
		if err != nil {
			t.Fatalf("RenderApprovedPlanView returned error: %v", err)
		}
		if string(got) != want {
			t.Errorf("rendered bytes\n got  %q\n want %q", got, want)
		}
	})
}

func TestRenderApprovedPlanViewPreservesBodyAndExtra(t *testing.T) {
	t.Parallel()
	t.Run("unknown keys and exact body", func(t *testing.T) {
		t.Parallel()
		testRenderUnknownKeysAndExactBody(t)
	})
	t.Run("malformed frontmatter refuses without output", func(t *testing.T) {
		t.Parallel()
		testRenderMalformedFrontmatterRefuses(t)
	})
	t.Run("invalid subject and time refuse without output", func(t *testing.T) {
		t.Parallel()
		testRenderInvalidSubjectAndTimeRefuses(t)
	})
}

func testRenderUnknownKeysAndExactBody(t *testing.T) {
	t.Helper()
	input := "---\ntrace_id: trace-1\ncustom:\n  nested: true\n  numbers: [1, 2]\n" +
		"extra_list:\n  - a\n  - b\n---\n\n# Heading\n\nBody\n"
	want := "---\ntrace_id: trace-1\ncustom:\n  nested: true\n  numbers:\n    - 1\n    - 2\n" +
		"extra_list:\n  - a\n  - b\nstatus: approved\napproved_by: 'uid:1000'\n" +
		"approved_at: 2026-12-20T10:30:45.123Z\n---\n\n\n# Heading\n\nBody\n"
	got, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, approvedTestTime())
	if err != nil {
		t.Fatalf("RenderApprovedPlanView returned error: %v", err)
	}
	if string(got) != want {
		t.Errorf("rendered bytes\n got  %q\n want %q", got, want)
	}
	doc, body := parseOrderedTestDoc(t, string(got))
	if body != "\n\n# Heading\n\nBody\n" {
		t.Errorf("reparsed body = %q, want %q", body, "\n\n# Heading\n\nBody\n")
	}
	custom := findOrderedField(t, doc.Fields, "custom")
	if len(custom.Fields) != 2 || custom.Fields[0].Key != "nested" || custom.Fields[1].Key != "numbers" {
		t.Errorf("custom nested fields changed: %+v", custom.Fields)
	}
}

func testRenderMalformedFrontmatterRefuses(t *testing.T) {
	t.Helper()
	for _, input := range []string{
		"a: 1\n---\nbody",
		"---\na: 1\n",
		"---\na: &anchor value\n---\nbody",
	} {
		got, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, approvedTestTime())
		if err == nil {
			t.Fatalf("RenderApprovedPlanView accepted %q", input)
		}
		if got != nil {
			t.Errorf("RenderApprovedPlanView returned output on refusal: %q", got)
		}
	}
}

func testRenderInvalidSubjectAndTimeRefuses(t *testing.T) {
	t.Helper()
	input := []byte("---\nstatus: review\n---\nbody")
	for _, subject := range []string{"", " uid:1000", "uid:1000 ", "uid\x001"} {
		if got, err := RenderApprovedPlanView(input, subject, approvedTestTime()); err == nil || got != nil {
			t.Errorf("subject %q: got output=%q err=%v, want refusal", subject, got, err)
		}
	}
	if got, err := RenderApprovedPlanView(input, approvedTestSubject, time.Time{}); err == nil || got != nil {
		t.Errorf("zero time: got output=%q err=%v, want refusal", got, err)
	}
}

func TestApprovedArchiveNameSuffixes(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 20, 10, 30, 45, 123_000_000, time.UTC)
	testApprovedArchiveValidNames(t, at)
	testApprovedArchiveInvalidInputs(t, at)
}

func testApprovedArchiveValidNames(t *testing.T, at time.Time) {
	t.Helper()
	cases := []struct {
		name      string
		requestID string
		at        time.Time
		collision int
		want      string
	}{
		{
			name:      "collision zero",
			requestID: "req-1",
			at:        at,
			collision: 0,
			want:      "req-1_plan_archived_2026-12-20T10-30-45-123Z.md",
		},
		{
			name:      "collision one",
			requestID: "req-1",
			at:        at,
			collision: 1,
			want:      "req-1_plan_archived_2026-12-20T10-30-45-123Z_1.md",
		},
		{
			name:      "collision max",
			requestID: "req-1",
			at:        at,
			collision: PlanArchiveMaxCollision,
			want:      "req-1_plan_archived_2026-12-20T10-30-45-123Z_99.md",
		},
		{
			name:      "offset converted to UTC",
			requestID: "req-2",
			at:        time.Date(2026, 12, 20, 12, 30, 45, 123_000_000, time.FixedZone("plus2", 7200)),
			collision: 0,
			want:      "req-2_plan_archived_2026-12-20T10-30-45-123Z.md",
		},
		{
			name:      "max request id length",
			requestID: strings.Repeat("a", PlanViewRequestIDMaxBytes),
			at:        at,
			collision: 0,
			want:      strings.Repeat("a", PlanViewRequestIDMaxBytes) + "_plan_archived_2026-12-20T10-30-45-123Z.md",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := ApprovedArchiveName(test.requestID, test.at, test.collision)
			if err != nil {
				t.Fatalf("ApprovedArchiveName returned error: %v", err)
			}
			if got != test.want {
				t.Errorf("name = %q, want %q", got, test.want)
			}
		})
	}
}

func testApprovedArchiveInvalidInputs(t *testing.T, at time.Time) {
	t.Helper()
	invalidRequests := []string{
		"",
		".",
		"..",
		strings.Repeat("a", PlanViewRequestIDMaxBytes+1),
		string([]byte{0xff}),
		"req/1",
		`req\1`,
		"req\x001",
		"req\n1",
		" req",
		"req ",
	}
	for index, requestID := range invalidRequests {
		t.Run("invalid request "+string(rune('a'+index)), func(t *testing.T) {
			t.Parallel()
			got, err := ApprovedArchiveName(requestID, at, 0)
			if err == nil || got != "" {
				t.Errorf("request %q: got name=%q err=%v, want refusal", requestID, got, err)
			}
		})
	}
	for _, collision := range []int{-1, PlanArchiveMaxCollision + 1} {
		got, err := ApprovedArchiveName("req-1", at, collision)
		if err == nil || got != "" {
			t.Errorf("collision %d: got name=%q err=%v, want refusal", collision, got, err)
		}
	}
	got, err := ApprovedArchiveName("req-1", time.Time{}, 0)
	if err == nil || got != "" {
		t.Errorf("zero time: got name=%q err=%v, want refusal", got, err)
	}
}
