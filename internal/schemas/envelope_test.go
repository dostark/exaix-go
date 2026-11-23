package schemas

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvelopeAcceptsCanonicalFixture(t *testing.T) {
	t.Parallel()
	raw := envelopeFixture(t, "canonical.json")
	decoded, err := DecodeAuthorityEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Fields["schema_version"].Number != "1" ||
		decoded.Fields["approved_plan"].Kind != KindNull ||
		decoded.Fields["skills"].Kind != KindList {
		t.Fatalf("unexpected authority envelope: %+v", decoded)
	}
	if digest, err := EnvelopeDigest(raw, AuthorityBindingsDigestSpec()); err != nil || digest == "" {
		t.Fatalf("canonical fixture digest %q, error %v", digest, err)
	}
}

func TestEnvelopeRejectsInvalidDocuments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw string
		code      IssueCode
	}{
		{"duplicate", `{"schema_version":1,"schema_version":1}`, IssueSyntaxError},
		{"nested duplicate", `{"schema_version":1,"route":{"route_id":"a","route_id":"b"}}`, IssueSyntaxError},
		{"unknown member", `{"schema_version":1,"extra":true}`, IssueUnrecognizedKeys},
		{"case variant", `{"schema_version":1,"Schema_Version":1}`, IssueUnrecognizedKeys},
		{"legacy version spelling", `{"schema_version":1,"version":1}`, IssueUnrecognizedKeys},
		{"unsupported version", `{"schema_version":2}`, IssueInvalidValue},
		{"fractional version", `{"schema_version":1.5}`, IssueInvalidType},
		{"null version", `{"schema_version":null}`, IssueInvalidType},
		{
			"unsafe integer",
			`{"schema_version":1,"portal_roots":[{"root_generation":9007199254740993.0}]}`,
			IssueInvalidValue,
		},
		{"nonfinite number", `{"schema_version":1,"portal_roots":[{"root_generation":1e400}]}`, IssueInvalidValue},
		{"root array", `[{"schema_version":1}]`, IssueInvalidType},
		{"excess bytes", strings.Repeat(" ", 1<<16) + `{"schema_version":1}`, IssueLimitExceeded},
		{
			"excess nesting",
			`{"schema_version":1,"skills":` + strings.Repeat("[", 8) + "0" + strings.Repeat("]", 8) + "}",
			IssueLimitExceeded,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeAuthorityEnvelope([]byte(tc.raw))
			assertDecodeIssue(t, err, tc.code)
			_, err = EnvelopeDigest([]byte(tc.raw), AuthorityBindingsDigestSpec())
			assertDecodeIssue(t, err, tc.code)
		})
	}
}

func TestMissingAndZeroAreSeparateFixtures(t *testing.T) {
	t.Parallel()
	_, missing := DecodeAuthorityEnvelope(envelopeFixture(t, "missing_version.json"))
	assertDecodeIssue(t, missing, IssueInvalidType)
	_, zero := DecodeAuthorityEnvelope(envelopeFixture(t, "zero_version.json"))
	assertDecodeIssue(t, zero, IssueInvalidValue)
}

func TestEnvelopeDigestSemantics(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, first, second string
		equal               bool
	}{
		{"order and whitespace", `{"schema_version":1,"route":null}`, `{ "route" : null, "schema_version" : 1 }`, true},
		{
			"excluded members",
			`{"schema_version":1,"binding_id":"a","digest":"one"}`,
			`{"schema_version":1,"binding_id":"b","digest":"two"}`,
			true,
		},
		{
			"declared sets",
			`{"schema_version":1,"skills":[{"resource_id":"b"},{"resource_id":"a"}],"portal_roots":[2,1]}`,
			`{"schema_version":1,"skills":[{"resource_id":"a"},{"resource_id":"b"}],"portal_roots":[1,2]}`,
			true,
		},
		{
			"undeclared order",
			`{"schema_version":1,"blueprint":{"actions":["read","write"]}}`,
			`{"schema_version":1,"blueprint":{"actions":["write","read"]}}`,
			false,
		},
		{"absent and null", `{"schema_version":1}`, `{"schema_version":1,"route":null}`, false},
		{
			"changed bound field",
			`{"schema_version":1,"operator_policy_revision":"a"}`,
			`{"schema_version":1,"operator_policy_revision":"b"}`,
			false,
		},
	}
	spec := AuthorityBindingsDigestSpec()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			first := []byte(tc.first)
			a, err := EnvelopeDigest(first, spec)
			if err != nil || !bytes.Equal(first, []byte(tc.first)) {
				t.Fatalf("first digest: %v, input changed: %v", err, string(first) != tc.first)
			}
			b, err := EnvelopeDigest([]byte(tc.second), spec)
			if err != nil || (a == b) != tc.equal {
				t.Fatalf("digest pair %q, %q, equal want %v, error %v", a, b, tc.equal, err)
			}
		})
	}
}

func TestDigestRejectsDuplicateSetElement(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"schema_version":1,"skills":[{"x":1,"y":2},{"y":2,"x":1}]}`,
		`{"schema_version":1,"portal_roots":[1,1.0]}`,
	} {
		_, err := EnvelopeDigest([]byte(raw), AuthorityBindingsDigestSpec())
		assertDecodeIssue(t, err, IssueInvalidValue)
	}
}

func TestDigestRejectsInvalidSpecOrSetShape(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"schema_version":1,"skills":null}`)
	_, err := EnvelopeDigest(raw, AuthorityBindingsDigestSpec())
	assertDecodeIssue(t, err, IssueInvalidType)
	for _, spec := range []DigestSpec{
		{Exclude: []string{"schema_version"}},
		{Exclude: []string{"typo"}},
		{Sets: []string{"schema_version"}},
		{Sets: []string{"typo"}},
		{Exclude: []string{"skills"}, Sets: []string{"skills"}},
	} {
		_, err = EnvelopeDigest([]byte(`{"schema_version":1}`), spec)
		assertDecodeIssue(t, err, IssueInvalidValue)
	}
}

func TestDigestMatchesRFC8785Vector(t *testing.T) {
	t.Parallel()
	// The property names are from the ordering example in RFC 8785 section 3.2.3.
	raw := []byte(`{"schema_version":1,"route":{"\ufb33":3,"\ud83d\ude00":2,"\u20ac":1}}`)
	got, err := EnvelopeDigest(raw, AuthorityBindingsDigestSpec())
	const want = "84b473bba031c539c45283c2ab08ff68aa0859ff46d28418cd39f6b603989e72"
	if err != nil || got.String() != want {
		t.Fatalf("got digest %q, error %v, want %q", got, err, want)
	}
}

func envelopeFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "envelope", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
