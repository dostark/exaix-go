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
		{"quoted newline", "\"line1\\nline2\"", "string", "line1\nline2"},
		{"quoted tab", "\"a\\tb\"", "string", "a\tb"},
		{"quoted unicode escape", "\"\\u0041\\u00e9\"", "string", "Aé"},
		{"quoted escaped quote", "\"say \\\"hi\\\"\"", "string", "say \"hi\""},
		{"quoted escaped backslash", "\"a\\\\b\"", "string", "a\\b"},
		{"quoted single doubled quote", "'it''s'", "string", "it's"},
		{"timestamp month zero", "2026-00-10", "string", "2026-00-10"},
		{"timestamp month thirteen", "2026-13-10", "string", "2026-13-10"},
		{"timestamp day zero", "2026-01-00", "string", "2026-01-00"},
		{"timestamp day thirty two", "2026-01-32", "string", "2026-01-32"},
		{"timestamp february thirty", "2026-02-30", "string", "2026-02-30"},
		{"timestamp non leap february", "2023-02-29", "string", "2023-02-29"},
		{"timestamp century non leap february", "1900-02-29", "string", "1900-02-29"},
		{"timestamp invalid month day", "9999-99-99", "string", "9999-99-99"},
		{"timestamp hour twenty four", "2026-01-02T24:00:00Z", "string", "2026-01-02T24:00:00Z"},
		{"timestamp minute sixty", "2026-01-02T03:60:00Z", "string", "2026-01-02T03:60:00Z"},
		{"timestamp second sixty", "2026-01-02T03:04:60Z", "string", "2026-01-02T03:04:60Z"},
		{"timestamp offset hour twenty four", "2026-01-02T03:04:05+24:00", "string", "2026-01-02T03:04:05+24:00"},
		{"timestamp offset minute sixty", "2026-01-02T03:04:05+00:60", "string", "2026-01-02T03:04:05+00:60"},
		{"timestamp offset ninety nine", "2026-01-02T03:04:05+99:99", "string", "2026-01-02T03:04:05+99:99"},
		{
			"timestamp negative offset hour twenty four",
			"2026-01-02T03:04:05-24:00",
			"string",
			"2026-01-02T03:04:05-24:00",
		},
		{"timestamp leap day", "2024-02-29T03:04:05Z", "timestamp", "2024-02-29T03:04:05.000Z"},
		{"timestamp century leap day", "2000-02-29", "timestamp", "2000-02-29T00:00:00.000Z"},
		{"timestamp max offset", "2026-01-02T03:04:05+23:59", "timestamp", "2026-01-01T03:05:05.000Z"},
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
		{"literal keep", "---\na: |+\n  x\n\n---\n", "x\n\n"},
		{"literal keep two blank lines", "---\na: |+\n  x\n\n\n---\n", "x\n\n\n"},
		{"literal keep one blank line", "---\na: |+\n\n---\n", "\n"},
		{"literal clip blank only", "---\na: |\n\n---\n", ""},
		{"folded clip blank only", "---\na: >\n\n\n---\n", ""},
		{"literal keep two line breaks", "---\na: |+\n\n\n---\n", "\n\n"},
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
	oversizedInteger := "---\na: " + strings.Repeat("9", 1025) + "\n---\n"
	limits := schemas.DefaultLimits()
	nesting := "---\na: " + strings.Repeat("[", limits.MaxNestingDepth+1) + "0" +
		strings.Repeat("]", limits.MaxNestingDepth+1) + "\n---\n"
	collection := "---\na: [" + strings.Repeat("0,", limits.MaxCollectionEntries) + "0]\n---\n"
	cases := []struct {
		name     string
		markdown string
	}{
		{"empty top-level flow map", "---\n{}\n---\n"},
		{"empty top-level flow map with spaces", "---\n{ }\n---\n"},
		{"oversized integer token", oversizedInteger},
		{"duplicate top-level key", "---\na: 1\na: 2\n---\n"},
		{"duplicate nested key", "---\nnested:\n  a: 1\n  a: 2\n---\n"},
		{"duplicate flow key", "---\nflow: {a: 1, a: 2}\n---\n"},
		{"unclosed quote", "---\na: 'unclosed\n---\n"},
		{"high surrogate escape", "---\na: \"\\uD800\"\n---\n"},
		{"low surrogate escape", "---\na: \"\\uDC00\"\n---\n"},
		{"long surrogate escape", "---\na: \"\\U0000DFFF\"\n---\n"},
		{"out of range unicode escape", "---\na: \"\\U00110000\"\n---\n"},
		{"truncated unicode escape", "---\na: \"\\u12\"\n---\n"},
		{"unknown escape", "---\na: \"\\q\"\n---\n"},
		{"malformed hex escape", "---\na: \"\\x1G\"\n---\n"},
		{"raw NUL in plain value", "---\na: a\x00b\n---\n"},
		{"raw ESC in quoted value", "---\na: \"a\x1bb\"\n---\n"},
		{"raw DEL in key", "---\na\x7fb: value\n---\n"},
		{"raw C1 NEL in flow value", "---\na: [one, two\u0085three]\n---\n"},
		{"raw C1 APC in block scalar", "---\na: |\n  line\u009f\n---\n"},
		{"raw control in comment", "---\na: 1 # comment\x1b\n---\n"},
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

func TestRenderApprovedPlanViewRejectsInvalidUTF8Subject(t *testing.T) {
	t.Parallel()
	input := []byte("---\nstatus: review\n---\nBODY")
	for _, subject := range []string{"uid:\xff", "\xff", "uid:1000\xe2\x82"} {
		got, err := RenderApprovedPlanView(input, subject, approvedTestTime())
		if err == nil || got != nil {
			t.Errorf("subject %q: render = %q, err = %v; want refusal", subject, got, err)
		}
	}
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

	t.Run("no html escaping", func(t *testing.T) {
		t.Parallel()
		line := `html_text: "\t<tag> a & > b"` + "\n" + `html_quote: "\t<tag> \"a & b\""`
		renderCase(t, line, line)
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

func TestPlanFrontmatterBlockScalarBoundaryRoundTrip(t *testing.T) {
	t.Parallel()
	t.Run("parse final keep at top-level map and sequence", func(t *testing.T) {
		t.Parallel()
		testBlockBoundaryParseFinalKeep(t)
	})
	t.Run("render final keep after approved keys", func(t *testing.T) {
		t.Parallel()
		testBlockBoundaryRenderFinalKeep(t)
	})
	t.Run("render block scalar contexts round-trip", func(t *testing.T) {
		t.Parallel()
		testBlockBoundaryRenderContexts(t)
	})
	t.Run("only line break block scalars", func(t *testing.T) {
		t.Parallel()
		testOnlyLineBreakBlockScalars(t)
	})
}

func testBlockBoundaryParseFinalKeep(t *testing.T) {
	t.Helper()
	doc, body := parseOrderedTestDoc(t, "---\nkeep: |+\n  a\n\n---\nbody")
	assertScalarField(t, doc, "keep", "string", "a\n\n")
	if body != "body" {
		t.Errorf("top-level body = %q, want %q", body, "body")
	}
	doc, body = parseOrderedTestDoc(t, "---\nouter:\n  keep: |+\n    a\n\n---\nbody")
	assertBlockContextValue(t, doc, "nested map")
	if body != "body" {
		t.Errorf("nested body = %q, want %q", body, "body")
	}
	doc, body = parseOrderedTestDoc(t, "---\nitems:\n  - |+\n    a\n\n---\nbody")
	assertBlockContextValue(t, doc, "sequence")
	if body != "body" {
		t.Errorf("sequence body = %q, want %q", body, "body")
	}
}

func assertBlockContextValue(t *testing.T, doc PlanFrontmatterOrdered, context string) {
	t.Helper()
	want := scalarValue("string", "a\n\n")
	switch context {
	case "top-level":
		assertScalarField(t, doc, "keep", "string", "a\n\n")
	case "nested map":
		outer := findOrderedField(t, doc.Fields, "outer")
		if outer.Kind != "map" || len(outer.Fields) != 1 {
			t.Fatalf("outer = kind %q fields %d, want one map field", outer.Kind, len(outer.Fields))
		}
		assertOrderedValue(t, "outer", outer.Fields[0].Value, want)
	case "sequence":
		items := findOrderedField(t, doc.Fields, "items")
		if items.Kind != "sequence" || len(items.Items) != 1 {
			t.Fatalf("items = kind %q items %d, want one sequence item", items.Kind, len(items.Items))
		}
		assertOrderedValue(t, "items", items.Items[0], want)
	default:
		t.Fatalf("unknown block context %q", context)
	}
}

func testBlockBoundaryRenderFinalKeep(t *testing.T) {
	t.Helper()
	input := "---\nstatus: review\napproved_by: old\napproved_at: 2026-01-01T00:00:00.000Z\n" +
		"keep: \"a\\n\\n\"\n---\nBODY"
	want := "---\nstatus: approved\napproved_by: 'uid:1000'\n" +
		"approved_at: 2026-12-20T10:30:45.123Z\nkeep: |+\n  a\n\n---\n\nBODY"
	got, err := RenderApprovedPlanView([]byte(input), approvedTestSubject, approvedTestTime())
	if err != nil {
		t.Fatalf("RenderApprovedPlanView returned error: %v", err)
	}
	if string(got) != want {
		t.Fatalf("rendered bytes\n got  %q\n want %q", got, want)
	}
	doc, _ := parseOrderedTestDoc(t, string(got))
	assertScalarField(t, doc, "status", "string", "approved")
	assertScalarField(t, doc, "approved_by", "string", approvedTestSubject)
	assertScalarField(t, doc, "approved_at", "timestamp", "2026-12-20T10:30:45.123Z")
	assertScalarField(t, doc, "keep", "string", "a\n\n")
}

func testBlockBoundaryRenderContexts(t *testing.T) {
	t.Helper()
	cases := []struct {
		name    string
		extra   string
		context string
	}{
		{"top-level", "keep: \"a\\n\\n\"", "top-level"},
		{"nested map", "outer:\n  keep: \"a\\n\\n\"", "nested map"},
		{"sequence", "items:\n  - \"a\\n\\n\"", "sequence"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			rendered := renderApprovedTestInput(t, test.extra)
			if !strings.Contains(rendered, "\n\n---\n\nBODY") {
				t.Errorf("rendered bytes do not preserve trailing keep blank line before delimiter:\n%q", rendered)
			}
			doc, _ := parseOrderedTestDoc(t, rendered)
			assertBlockContextValue(t, doc, test.context)
		})
	}
}

func testOnlyLineBreakBlockScalars(t *testing.T) {
	t.Helper()
	cases := []struct {
		name  string
		value string
	}{
		{"one line break", "\n"},
		{"two line breaks", "\n\n"},
		{"three line breaks", "\n\n\n"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			extra := "only_breaks: \"" + strings.ReplaceAll(test.value, "\n", `\n`) + "\""
			got := renderApprovedTestInput(t, extra)
			wantSuffix := "only_breaks: |+\n" + strings.Repeat("\n", len(test.value)) + "---\n\nBODY"
			if !strings.HasSuffix(got, wantSuffix) {
				t.Errorf("rendered suffix\n got  %q\n want %q", got, wantSuffix)
			}
			doc, _ := parseOrderedTestDoc(t, got)
			assertScalarField(t, doc, "only_breaks", "string", test.value)
		})
	}
}

func TestFixPlanFrontmatterBlankBlockScalarReadsLikeReference(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"literal strip spaces", "a: |-\n  \n", ""},
		{"literal clip spaces", "a: |\n  \n", ""},
		{"literal keep spaces", "a: |+\n  \n", "\n"},
		{"folded strip spaces", "a: >-\n  \n", ""},
		{"folded clip spaces", "a: >\n  \n", ""},
		{"folded keep spaces", "a: >+\n  \n", "\n"},
		{"strip spaces before next key", "a: |-\n    \nb: 1\n", ""},
		{"keep spaces before next key", "a: |+\n    \n      \nb: 1\n", "\n\n"},
		{"strip tab below indent", "a: |-\n\t\n", ""},
		{"indented tab is content", "a: |-\n  \t\n", "\t"},
		{"explicit indent keeps spaces", "a: |2\n    \n", "  \n"},
		{"ideographic space is content", "a: |\n  \u3000\n", "\u3000\n"},
		{"em space is content", "a: |-\n \u2003\n", "\u2003"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			doc, _ := parseOrderedTestDoc(t, "---\n"+test.yaml+"---\n")
			assertScalarField(t, doc, "a", "string", test.want)
		})
	}
}

func TestFixPlanFrontmatterKeepsUnicodeSpaces(t *testing.T) {
	t.Parallel()
	t.Run("flow and marker-like text", func(t *testing.T) {
		t.Parallel()
		doc, _ := parseOrderedTestDoc(t, "---\nseq: [\u3000a\u3000, \u2003]\nflow: {\u3000k: v}\n"+
			"nested:\n  ---\u3000\ndots:\n  ...\u2003\n---\n")
		assertOrderedValue(t, "seq", findOrderedField(t, doc.Fields, "seq"), seqValue(
			scalarValue("string", "\u3000a\u3000"), scalarValue("string", "\u2003"),
		))
		assertOrderedValue(t, "flow", findOrderedField(t, doc.Fields, "flow"), mapValue(
			field("\u3000k", scalarValue("string", "v")),
		))
		assertScalarField(t, doc, "nested", "string", "---\u3000")
		assertScalarField(t, doc, "dots", "string", "...\u2003")
	})
	t.Run("unicode space line is not blank", func(t *testing.T) {
		t.Parallel()
		for _, markdown := range []string{
			"---\n\u3000\na: 1\n---\n",
			"---\na: 1\n\u2003\n---\n",
			"---\na: |\n  x\n\u3000\n---\n",
		} {
			if _, _, err := ParsePlanFrontmatterOrdered([]byte(markdown)); err == nil {
				t.Errorf("ParsePlanFrontmatterOrdered accepted %q", markdown)
			}
		}
	})
}

func TestFixPlanFrontmatterRenderParseRoundTripsBlankLikeStrings(t *testing.T) {
	t.Parallel()
	values := []struct {
		name  string
		value string
	}{
		{"line break", "\n"},
		{"ideographic space", "\u3000\n"},
		{"em space", "\u2003\n"},
		{"ideographic space first line", "\u3000\n  x\ny"},
		{"em space first line", "\u2003\n  x\ny"},
		{"ideographic space last line", "x\n\u3000"},
		{"only unicode space lines", "\u3000\n\u2003"},
	}
	for _, test := range values {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			quoted := "\"" + strings.ReplaceAll(test.value, "\n", `\n`) + "\""
			extra := "top: " + quoted + "\nnested:\n  inner: " + quoted + "\n  after: 1\n" +
				"items:\n  - " + quoted + "\n  - 2"
			doc, _ := parseOrderedTestDoc(t, renderApprovedTestInput(t, extra))
			want := scalarValue("string", test.value)
			assertOrderedValue(t, "top", findOrderedField(t, doc.Fields, "top"), want)
			assertOrderedValue(t, "nested", findOrderedField(t, doc.Fields, "nested"), mapValue(
				field("inner", want), field("after", scalarValue("int", "1")),
			))
			assertOrderedValue(t, "items", findOrderedField(t, doc.Fields, "items"), seqValue(
				want, scalarValue("int", "2"),
			))
		})
	}
}

func TestPlanFrontmatterQuotesAndComments(t *testing.T) {
	t.Parallel()
	const markdown = `---
plain_apostrophe: it's fine # trailing comment
plain_double: say "hi" now # trailing comment
plain_unbalanced: 5" pipe # trailing comment
it's: apostrophe key # key comment
say "hi": double quote key # key comment
list:
  - it's fine # item comment
  - say "hi" now # item comment
  - 'quoted # item'
flow: [it's fine, "say \"hi\" # inside", 'x # y'] # flow comment
flow_map: {it's: fine, "a # b": 'c # d'} # flow map comment
---
body`
	doc, body := parseOrderedTestDoc(t, markdown)
	assertScalarField(t, doc, "plain_apostrophe", "string", "it's fine")
	assertScalarField(t, doc, "plain_double", "string", `say "hi" now`)
	assertScalarField(t, doc, "plain_unbalanced", "string", `5" pipe`)
	assertScalarField(t, doc, "it's", "string", "apostrophe key")
	assertScalarField(t, doc, `say "hi"`, "string", "double quote key")
	list := findOrderedField(t, doc.Fields, "list")
	if list.Kind != "sequence" || len(list.Items) != 3 {
		t.Fatalf("list = kind %q items %d, want three sequence items", list.Kind, len(list.Items))
	}
	assertOrderedValue(t, "list", list, seqValue(
		scalarValue("string", "it's fine"),
		scalarValue("string", `say "hi" now`),
		scalarValue("string", "quoted # item"),
	))
	flow := findOrderedField(t, doc.Fields, "flow")
	if flow.Kind != "sequence" || len(flow.Items) != 3 {
		t.Fatalf("flow = kind %q items %d, want three sequence items", flow.Kind, len(flow.Items))
	}
	assertOrderedValue(t, "flow", flow, seqValue(
		scalarValue("string", "it's fine"),
		scalarValue("string", `say "hi" # inside`),
		scalarValue("string", "x # y"),
	))
	flowMap := findOrderedField(t, doc.Fields, "flow_map")
	assertOrderedValue(t, "flow_map", flowMap, mapValue(
		field("it's", scalarValue("string", "fine")),
		field("a # b", scalarValue("string", "c # d")),
	))
	if body != "body" {
		t.Errorf("body = %q, want %q", body, "body")
	}

	t.Run("render round-trip", func(t *testing.T) {
		t.Parallel()
		extra := strings.Join([]string{
			"plain_apostrophe: it's fine # trailing comment",
			`plain_double: say "hi" now # trailing comment`,
			`plain_unbalanced: 5" pipe # trailing comment`,
			"it's: apostrophe key # key comment",
			`say "hi": double quote key # key comment`,
			"list:",
			"  - it's fine # item comment",
			`  - say "hi" now # item comment`,
			"flow: [it's fine, \"say \\\"hi\\\" # inside\", 'x # y'] # flow comment",
			"flow_map: {it's: fine, \"a # b\": 'c # d'} # flow map comment",
		}, "\n")
		rendered := renderApprovedTestInput(t, extra)
		parsed, _ := parseOrderedTestDoc(t, rendered)
		assertScalarField(t, parsed, "plain_apostrophe", "string", "it's fine")
		assertScalarField(t, parsed, "plain_double", "string", `say "hi" now`)
		assertScalarField(t, parsed, "plain_unbalanced", "string", `5" pipe`)
		assertScalarField(t, parsed, "it's", "string", "apostrophe key")
		assertScalarField(t, parsed, `say "hi"`, "string", "double quote key")
		list := findOrderedField(t, parsed.Fields, "list")
		assertOrderedValue(t, "list", list, seqValue(
			scalarValue("string", "it's fine"),
			scalarValue("string", `say "hi" now`),
		))
		flow := findOrderedField(t, parsed.Fields, "flow")
		assertOrderedValue(t, "flow", flow, seqValue(
			scalarValue("string", "it's fine"),
			scalarValue("string", `say "hi" # inside`),
			scalarValue("string", "x # y"),
		))
		flowMap := findOrderedField(t, parsed.Fields, "flow_map")
		assertOrderedValue(t, "flow_map", flowMap, mapValue(
			field("it's", scalarValue("string", "fine")),
			field("a # b", scalarValue("string", "c # d")),
		))
	})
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

// assertOrderedReadAndRoundTrip checks one parsed field, then checks the same field after render and reparse.
func assertOrderedReadAndRoundTrip(t *testing.T, yamlText, key string, want PlanFrontmatterOrderedValue) {
	t.Helper()
	doc, _ := parseOrderedTestDoc(t, "---\n"+yamlText+"---\n")
	assertOrderedValue(t, key, findOrderedField(t, doc.Fields, key), want)
	rendered, err := RenderApprovedPlanView([]byte("---\n"+yamlText+"---\n"), approvedTestSubject, approvedTestTime())
	if err != nil {
		t.Fatalf("RenderApprovedPlanView returned error: %v", err)
	}
	reparsed, _ := parseOrderedTestDoc(t, string(rendered))
	assertOrderedValue(t, key, findOrderedField(t, reparsed.Fields, key), want)
}

func assertOrderedRefused(t *testing.T, yamlText string) {
	t.Helper()
	if _, _, err := ParsePlanFrontmatterOrdered([]byte("---\n" + yamlText + "---\n")); err == nil {
		t.Errorf("ParsePlanFrontmatterOrdered accepted %q", yamlText)
	}
}

type orderedReadCase struct {
	name string
	yaml string
	want PlanFrontmatterOrderedValue
}

func testOrderedReadCases(t *testing.T, cases []orderedReadCase) {
	t.Helper()
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			assertOrderedReadAndRoundTrip(t, test.yaml, "a", test.want)
		})
	}
}

func TestFixPlanFrontmatterFoldedBlankBesideMoreIndentedKeepsNewline(t *testing.T) {
	t.Parallel()
	testOrderedReadCases(t, []orderedReadCase{
		{"before more indented", "a: >\n  a\n\n   c\n", scalarValue("string", "a\n\n c\n")},
		{"after more indented", "a: >-2\n   c\n  \n  b\n", scalarValue("string", " c\n\nb")},
		{"two blanks between more indented", "a: >2\n   a\n\n\n   b\n", scalarValue("string", " a\n\n\n b\n")},
		{"tab more indented", "a: >-\n  a\n\n  \tb\n", scalarValue("string", "a\n\n\tb")},
		{"leading blank before more indented", "a: >2-\n\n   a\n", scalarValue("string", "\n a")},
		{"blank between plain lines", "a: >-\n  a\n\n  b\n", scalarValue("string", "a\nb")},
	})
}

func TestFixPlanFrontmatterOwnLineBlockHeaderUsesParentIndent(t *testing.T) {
	t.Parallel()
	testOrderedReadCases(t, []orderedReadCase{
		{"explicit indicator", "a:\n  |2\n    x\n", scalarValue("string", "  x\n")},
		{"explicit indicator one", "a:\n |1\n  x\n", scalarValue("string", " x\n")},
		{"content at header indent", "a:\n  |-\n  x\n", scalarValue("string", "x")},
		{"content below header indent", "a:\n    |\n  x\n", scalarValue("string", "x\n")},
		{"comment-like content", "a:\n  >-\n  # c\n", scalarValue("string", "# c")},
		{"tab content", "a:\n  |\n  \t\n", scalarValue("string", "\t\n")},
		{"leading blank line", "a:\n  |\n\n  x\n", scalarValue("string", "\nx\n")},
		{"next key", "a:\n  |\n  x\nz: 1\n", scalarValue("string", "x\n")},
		{"sequence item", "a:\n  -\n   |2\n      x\n", seqValue(scalarValue("string", "  x\n"))},
		{
			"nested mapping", "a:\n  b:\n    |\n    x\n  c: 1\n",
			mapValue(field("b", scalarValue("string", "x\n")), field("c", scalarValue("int", "1"))),
		},
		{
			"mapping in sequence", "a:\n  - b:\n      >-2\n        x\n",
			seqValue(mapValue(field("b", scalarValue("string", "  x")))),
		},
	})
}

func TestFixRenderApprovedPlanViewEscapesNonCharacters(t *testing.T) {
	t.Parallel()
	extra := "\"k\\uFFFE\": \"v\\uFFFF\"\nmulti: \"a\\uFFFF\\nb\"\nitems:\n  - \"\\uFFFE\"\n  - \"x\\n\\uFFFE\"\n" +
		"nested:\n  \"\\uFFFF\": \ufffe"
	want := "---\nstatus: approved\napproved_by: 'uid:1000'\napproved_at: 2026-12-20T10:30:45.123Z\n" +
		`"k\ufffe": "v\uffff"` + "\n" + `multi: "a\uffff\nb"` + "\nitems:\n" + `  - "\ufffe"` + "\n" +
		`  - "x\n\ufffe"` + "\nnested:\n" + `  "\uffff": "\ufffe"` + "\n---\n\nBODY"
	got := renderApprovedTestInput(t, extra)
	if got != want {
		t.Fatalf("rendered bytes\n got  %q\n want %q", got, want)
	}
	doc, _ := parseOrderedTestDoc(t, got)
	assertScalarField(t, doc, "k\ufffe", "string", "v\uffff")
	assertScalarField(t, doc, "multi", "string", "a\uffff\nb")
	assertOrderedValue(t, "items", findOrderedField(t, doc.Fields, "items"), seqValue(
		scalarValue("string", "\ufffe"), scalarValue("string", "x\n\ufffe"),
	))
	assertOrderedValue(t, "nested", findOrderedField(t, doc.Fields, "nested"), mapValue(
		field("\uffff", scalarValue("string", "\ufffe")),
	))
}

func TestFixPlanFrontmatterDocumentEndLineIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("column zero plain line", func(t *testing.T) {
		t.Parallel()
		for _, yamlText := range []string{
			"... x: 1\n",
			"a: 1\n... x: 2\n",
			"a: 1\n...\tx: 2\n",
			"a:\n- 1\n... x: 1\n",
			"a:\n  b: 1\n... x: 2\n",
			"a: |\n  x\n... y: 1\n",
			"{a: 1}\n... x\n",
		} {
			assertOrderedRefused(t, yamlText)
		}
	})
	t.Run("indented or attached text is a key", func(t *testing.T) {
		t.Parallel()
		assertOrderedReadAndRoundTrip(t, "a:\n  ... x: 1\n", "a", mapValue(field("... x", scalarValue("int", "1"))))
		assertOrderedReadAndRoundTrip(t, "...a: 1\n", "...a", scalarValue("int", "1"))
		assertOrderedReadAndRoundTrip(t, "a: ... x\n", "a", scalarValue("string", "... x"))
	})
	t.Run("render quotes a top level key only", func(t *testing.T) {
		t.Parallel()
		got := renderApprovedTestInput(t, "'... a': 1\nnested:\n  '... b': ... c")
		want := "---\nstatus: approved\napproved_by: 'uid:1000'\napproved_at: 2026-12-20T10:30:45.123Z\n" +
			"'... a': 1\nnested:\n  ... b: ... c\n---\n\nBODY"
		if got != want {
			t.Fatalf("rendered bytes\n got  %q\n want %q", got, want)
		}
		doc, _ := parseOrderedTestDoc(t, got)
		assertScalarField(t, doc, "... a", "int", "1")
	})
}

func TestParsePlanFrontmatterOrderedLargeIntegerBound(t *testing.T) {
	t.Parallel()
	atBound := strings.Repeat("9", orderedYAMLIntMaxDigits)
	overBound := atBound + "9"
	t.Run("at bound accepted", func(t *testing.T) {
		t.Parallel()
		doc, body := parseOrderedTestDoc(t, "---\na: "+atBound+"\n---\n")
		assertScalarField(t, doc, "a", "int", atBound)
		if body != "" {
			t.Errorf("body = %q, want empty", body)
		}
	})
	t.Run("over bound refused", func(t *testing.T) {
		t.Parallel()
		doc, body, err := ParsePlanFrontmatterOrdered([]byte("---\na: " + overBound + "\n---\n"))
		if err == nil {
			t.Fatalf("ParsePlanFrontmatterOrdered accepted %d digits", len(overBound))
		}
		if len(doc.Fields) != 0 || body != "" {
			t.Errorf("refusal returned partial result: fields=%d body=%q", len(doc.Fields), body)
		}
	})
}

func TestParsePlanFrontmatterOrderedRecordedDivergences(t *testing.T) {
	t.Parallel()
	t.Run("refused bounded grammar forms", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			yaml string
		}{
			{"indentationless block sequence", "key:\n- item\n"},
			{"flow key attached value", "a: {p:1}\n"},
			{"nested flow sequence", "a: {p:[1]}\n"},
			{"nested flow mapping", "a: {p:{a: 1}}\n"},
			{"nested empty flow map", "a: {p:{}}\n"},
			{"unknown double quote escape", "a: \"\\q\"\n"},
			{"short hex escape", "a: \"\\x4\"\n"},
			{"high surrogate escape", "a: \"\\uD800\"\n"},
			{"out of range escape", "a: \"\\U00110000\"\n"},
			{"short unicode escape", "a: \"\\U0000004\"\n"},
		}
		for _, test := range cases {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()
				assertOrderedRefused(t, test.yaml)
			})
		}
	})
	t.Run("recorded scalar reads", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			yaml string
			key  string
			want PlanFrontmatterOrderedValue
		}{
			{"year above range", "a: 10000-01-02\n", "a", scalarValue("string", "10000-01-02")},
			{"year below range", "a: -0001-01-02\n", "a", scalarValue("string", "-0001-01-02")},
			{"year max timestamp", "a: 9999-12-31\n", "a", scalarValue("timestamp", "9999-12-31T00:00:00.000Z")},
			{"invalid date no rollover", "a: 2026-02-30\n", "a", scalarValue("string", "2026-02-30")},
			{"leading comma", "a: ,x\n", "a", scalarValue("string", ",x")},
			{"leading bracket", "a: ]x\n", "a", scalarValue("string", "]x")},
			{"leading brace", "a: }x\n", "a", scalarValue("string", "}x")},
			{"bare dash", "a: -\n", "a", scalarValue("string", "-")},
			{"punctuation sequence item", "a: [- a]\n", "a", seqValue(scalarValue("string", "- a"))},
			{"tab after colon", "b: x:\ty\n", "b", scalarValue("string", "x:\ty")},
			{"plain question", "a: ?\n", "a", scalarValue("string", "?")},
			{"tilde key", "~: 1\n", "~", scalarValue("int", "1")},
			{"true key", "TRUE: 1\n", "TRUE", scalarValue("int", "1")},
			{"leading zero trailing dot", "a: 09.\n", "a", scalarValue("float", "9")},
			{"leading zero exponent", "a: 02E2\n", "a", scalarValue("float", "200")},
			{"trailing underscore int", "a: 1_\n", "a", scalarValue("int", "1")},
			{"first line doc end prefix", "--- x: 1\n", "--- x", scalarValue("int", "1")},
			{"document start prefix key", "---a: 1\n", "---a", scalarValue("int", "1")},
			{
				"nested sequence and map items", "c:\n  - -\n  - k: 1\n", "c",
				seqValue(
					seqValue(scalarValue("null", "null")),
					mapValue(field("k", scalarValue("int", "1"))),
				),
			},
			{
				"single quoted flow key hash value", "a: {'p':#c}\n", "a",
				mapValue(field("p", scalarValue("string", "#c"))),
			},
			{
				"vertical bar root key", "|:\n  a: 1\n", "|",
				mapValue(field("a", scalarValue("int", "1"))),
			},
			{"greater than root key", ">: x\n", ">", scalarValue("string", "x")},
			{"colon token keeps hash", "a: b:# c\n", "a", scalarValue("string", "b:# c")},
			{"comma token keeps hash", "a: b,# c\n", "a", scalarValue("string", "b,# c")},
			{"flow comma keeps hash", "a: [x,#y]\n", "a", seqValue(
				scalarValue("string", "x"), scalarValue("string", "#y"),
			)},
			{"flow colon keeps hash", "a: [x:#y]\n", "a", seqValue(scalarValue("string", "x:#y"))},
			{"spaced comment stripped", "a: b # c\n", "a", scalarValue("string", "b")},
		}
		for _, test := range cases {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()
				doc, _ := parseOrderedTestDoc(t, "---\n"+test.yaml+"---\n")
				assertOrderedValue(t, test.key, findOrderedField(t, doc.Fields, test.key), test.want)
			})
		}
	})
	t.Run("recorded block scalar blank and tab lines", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			yaml string
			want string
		}{
			{"same line over indented blank", "a: |\n    \n  x\n", "  \nx\n"},
			{"same line blank before indented", "a: |\n  \n   x\n", "\nx\n"},
			{"own line over indented blank", "a:\n  |\n    \n  x\n", "  \nx\n"},
			{"own line blank before indented", "a:\n  |\n  \n   x\n", "\nx\n"},
			{"same line indented tab", "a: |\n  \t\n", "\t\n"},
			{"same line bare tab", "a: |-\n\t\n", ""},
			{"own line indented tab", "a:\n  |\n  \t\n", "\t\n"},
			{"own line bare tab", "a:\n  |\n\t\n", ""},
		}
		for _, test := range cases {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()
				doc, _ := parseOrderedTestDoc(t, "---\n"+test.yaml+"---\n")
				assertScalarField(t, doc, "a", "string", test.want)
			})
		}
	})
	t.Run("recorded escape forms", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			yaml string
			want string
		}{
			{"control escapes", "a: \"\\0\\a\\b\\t\\n\\v\\f\\r\\e\"\n", "\x00\a\b\t\n\v\f\r\x1b"},
			{"special escapes", "a: \"\\ \\\"\\/\\\\\\N\\_\\L\\P\"\n", " \"/\\\u0085\u00a0\u2028\u2029"},
			{"hex escapes", "a: \"\\x41\\u0042\\U00000043\"\n", "ABC"},
			{"supplemental escape", "a: \"\\U0001F600\"\n", "😀"},
		}
		for _, test := range cases {
			t.Run(test.name, func(t *testing.T) {
				t.Parallel()
				doc, _ := parseOrderedTestDoc(t, "---\n"+test.yaml+"---\n")
				assertScalarField(t, doc, "a", "string", test.want)
			})
		}
	})
	t.Run("raw noncharacters accepted and escaped on render", func(t *testing.T) {
		t.Parallel()
		markdown := "---\nstatus: review\nraw: \ufffe\uffff\nkey\ufffe: value\n---\nBODY"
		doc, body := parseOrderedTestDoc(t, markdown)
		assertScalarField(t, doc, "raw", "string", "\ufffe\uffff")
		assertScalarField(t, doc, "key\ufffe", "string", "value")
		if body != "BODY" {
			t.Errorf("body = %q, want %q", body, "BODY")
		}
		rendered, err := RenderApprovedPlanView([]byte(markdown), approvedTestSubject, approvedTestTime())
		if err != nil {
			t.Fatalf("RenderApprovedPlanView returned error: %v", err)
		}
		if !strings.Contains(string(rendered), `raw: "\ufffe\uffff"`) ||
			!strings.Contains(string(rendered), `"key\ufffe": value`) {
			t.Errorf("rendered view does not escape noncharacters:\n%q", rendered)
		}
		reparsed, _ := parseOrderedTestDoc(t, string(rendered))
		assertScalarField(t, reparsed, "raw", "string", "\ufffe\uffff")
		assertScalarField(t, reparsed, "key\ufffe", "string", "value")
	})
}

func TestRenderApprovedPlanViewBoundsOutput(t *testing.T) {
	t.Parallel()
	prefix := "---\nstatus: review\n---\n"
	renderedPrefix, err := RenderApprovedPlanView([]byte(prefix), approvedTestSubject, approvedTestTime())
	if err != nil {
		t.Fatalf("RenderApprovedPlanView returned error: %v", err)
	}
	atLimitBody := strings.Repeat("x", schemas.MaxDocumentBytes-len(renderedPrefix))
	t.Run("at limit accepted", func(t *testing.T) {
		t.Parallel()
		source := prefix + atLimitBody
		if len(source) > schemas.MaxDocumentBytes {
			t.Fatalf("source length %d exceeds the parser bound", len(source))
		}
		got, renderErr := RenderApprovedPlanView([]byte(source), approvedTestSubject, approvedTestTime())
		if renderErr != nil {
			t.Fatalf("RenderApprovedPlanView returned error: %v", renderErr)
		}
		if len(got) != schemas.MaxDocumentBytes {
			t.Errorf("rendered length = %d, want %d", len(got), schemas.MaxDocumentBytes)
		}
	})
	t.Run("over limit refused without output", func(t *testing.T) {
		t.Parallel()
		source := prefix + atLimitBody + "x"
		if len(source) > schemas.MaxDocumentBytes {
			t.Fatalf("source length %d exceeds the parser bound", len(source))
		}
		got, renderErr := RenderApprovedPlanView([]byte(source), approvedTestSubject, approvedTestTime())
		if renderErr == nil || got != nil {
			t.Errorf("RenderApprovedPlanView accepted oversized output: len=%d err=%v", len(got), renderErr)
		}
		if renderErr != nil && len(renderErr.Error()) > 120 {
			t.Errorf("render error is not bounded: %d bytes", len(renderErr.Error()))
		}
	})
}

func TestFixPlanFrontmatterFlowPlainKeyNeedsSeparatedColon(t *testing.T) {
	t.Parallel()
	t.Run("attached value is refused", func(t *testing.T) {
		t.Parallel()
		for _, yamlText := range []string{
			"a: {p:1}\n",
			"{p:1}\n",
			"a: {url:http://x}\n",
			"a: {p :1}\n",
			"a: {p: 1,q:2}\n",
			"a: {p:'x'}\n",
			"a: {p:\"x\"}\n",
			"a: {p::1}\n",
		} {
			assertOrderedRefused(t, yamlText)
		}
	})
	t.Run("separated colon and quoted key", func(t *testing.T) {
		t.Parallel()
		one := mapValue(field("p", scalarValue("int", "1")))
		null := mapValue(field("p", scalarValue("null", "null")))
		testOrderedReadCases(t, []orderedReadCase{
			{"space", "a: {p: 1}\n", one},
			{"tab", "a: {p:\t1}\n", one},
			{"space before colon", "a: {p : 1}\n", one},
			{"closing brace", "a: {p:}\n", null},
			{"comma", "a: {p:,}\n", null},
			{"double quoted key", "a: {\"p\":1}\n", one},
			{"single quoted key", "a: {'p':1}\n", one},
		})
	})
}
