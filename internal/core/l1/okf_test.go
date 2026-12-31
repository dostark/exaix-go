package l1

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

func TestParseAndFormatOKFEntry(t *testing.T) {
	original := OKFEntry{
		ID:         "okf-auth-001",
		TraceID:    "trace-auth-001",
		Portal:     "payments",
		CodeHash:   "sha256:0123456789abcdef",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Source:     "operator",
		Status:     OKFStatusActive,
		Supersedes: "okf-auth-000",
		Title:      "JWT clock skew: allow 30s",
		Tags:       []string{"auth", "jwt"},
		CreatedAt:  "2026-12-31T00:00:00Z",
		Principal:  "alice",
		Body:       "# JWT clock skew\n\nAllow up to 30 seconds of skew.",
	}

	encoded, err := FormatOKFEntry(original)
	if err != nil {
		t.Fatalf("FormatOKFEntry: %v", err)
	}
	parsed, err := ParseOKFEntry(encoded)
	if err != nil {
		t.Fatalf("ParseOKFEntry: %v", err)
	}
	if !reflect.DeepEqual(parsed, original) {
		t.Fatalf("round-trip mismatch:\ngot  = %+v\nwant = %+v", parsed, original)
	}
}

func TestParseOKFEntryDefaultsAndTitleFallback(t *testing.T) {
	raw := []byte("---\nid: okf-default-1\nportal: demo\n---\n\n# Derived Heading\n\nBody text here.\n")
	entry, err := ParseOKFEntry(raw)
	if err != nil {
		t.Fatalf("ParseOKFEntry: %v", err)
	}
	if entry.Status != OKFStatusPending {
		t.Fatalf("default status = %q, want %q", entry.Status, OKFStatusPending)
	}
	if entry.TrustLevel != schemas.MemoryTrustUntrusted {
		t.Fatalf("default trust_level = %q, want %q", entry.TrustLevel, schemas.MemoryTrustUntrusted)
	}
	if entry.Title != "Derived Heading" {
		t.Fatalf("derived title = %q, want %q", entry.Title, "Derived Heading")
	}

	noHeading := []byte("---\nid: okf-no-heading\n---\nJust plain text.\n")
	entry2, err := ParseOKFEntry(noHeading)
	if err != nil {
		t.Fatalf("ParseOKFEntry no heading: %v", err)
	}
	if entry2.Title != "okf-no-heading" {
		t.Fatalf("fallback title = %q, want %q", entry2.Title, "okf-no-heading")
	}
}

func TestParseOKFEntryRejectsInvalidInputs(t *testing.T) {
	tests := []struct {
		name string
		raw  []byte
	}{
		{name: "no frontmatter", raw: []byte("# Just markdown")},
		{name: "unclosed frontmatter", raw: []byte("---\nid: okf-1\n")},
		{name: "invalid utf8", raw: []byte("---\nid: \xff\n---\nbody")},
		{name: "invalid yaml", raw: []byte("---\nid: [unterminated\n---\nbody")},
		{name: "non-map frontmatter", raw: []byte("---\n- item1\n- item2\n---\nbody")},
		{name: "missing id", raw: []byte("---\nportal: demo\nstatus: active\n---\nbody")},
		{name: "self supersede", raw: []byte("---\nid: okf-1\nsupersedes: okf-1\nstatus: active\n---\nbody")},
		{name: "unknown status", raw: []byte("---\nid: okf-1\nstatus: published\n---\nbody")},
		{name: "unknown trust", raw: []byte("---\nid: okf-1\ntrust_level: admin\n---\nbody")},
		{name: "unknown key", raw: []byte("---\nid: okf-1\nextra_field: bad\n---\nbody")},
		{name: "control char in id", raw: []byte("---\nid: \"okf\\x07bad\"\n---\nbody")},
		{name: "non-string tags", raw: []byte("---\nid: okf-1\ntags: [123]\n---\nbody")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseOKFEntry(tc.raw)
			if !errors.Is(err, ErrOKFInvalid) {
				t.Fatalf("ParseOKFEntry(%s) err = %v, want ErrOKFInvalid", tc.name, err)
			}
		})
	}
}

func TestOKFSupersedeChain(t *testing.T) {
	first := OKFEntry{
		ID:         "okf-1",
		Portal:     "demo",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Status:     OKFStatusActive,
		Body:       "v1 guidance",
	}
	second, err := SupersedeOKFEntry(first, OKFEntry{
		ID:         "okf-2",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Status:     OKFStatusActive,
		Body:       "v2 guidance",
	})
	if err != nil {
		t.Fatalf("SupersedeOKFEntry(v2): %v", err)
	}
	if second.Supersedes != "okf-1" || second.Portal != "demo" {
		t.Fatalf("second = %+v, want supersedes=okf-1 portal=demo", second)
	}
	if first.Status != OKFStatusActive || first.Supersedes != "" {
		t.Fatalf("prior mutated: %+v", first)
	}

	third, err := SupersedeOKFEntry(second, OKFEntry{
		ID:         "okf-3",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Status:     OKFStatusActive,
		Body:       "v3 guidance",
	})
	if err != nil {
		t.Fatalf("SupersedeOKFEntry(v3): %v", err)
	}

	// Security negative control: pending and deleted entries must NOT supersede active entries.
	pendingAttempt := OKFEntry{
		ID:         "okf-pending",
		Portal:     "demo",
		TrustLevel: schemas.MemoryTrustUntrusted,
		Status:     OKFStatusPending,
		Supersedes: "okf-3",
		Body:       "untrusted pending candidate",
	}
	deletedAttempt := OKFEntry{
		ID:         "okf-deleted",
		Portal:     "demo",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Status:     OKFStatusDeleted,
		Supersedes: "okf-3",
		Body:       "deleted entry",
	}

	resolved := ResolveOKFSupersedeChain([]OKFEntry{first, second, third, pendingAttempt, deletedAttempt})
	byID := make(map[string]OKFStatus, len(resolved))
	for _, item := range resolved {
		byID[item.ID] = item.Status
	}
	if byID["okf-1"] != OKFStatusSuperseded {
		t.Fatalf("okf-1 status = %q, want superseded", byID["okf-1"])
	}
	if byID["okf-2"] != OKFStatusSuperseded {
		t.Fatalf("okf-2 status = %q, want superseded", byID["okf-2"])
	}
	if byID["okf-3"] != OKFStatusActive {
		t.Fatalf("okf-3 status = %q, want active (must not be superseded by pending/deleted)", byID["okf-3"])
	}
	if byID["okf-pending"] != OKFStatusPending {
		t.Fatalf("okf-pending status = %q, want pending", byID["okf-pending"])
	}

	// Self-supersede rejected.
	if _, err := SupersedeOKFEntry(first, OKFEntry{ID: first.ID}); !errors.Is(err, ErrOKFInvalid) {
		t.Fatalf("self-supersede err = %v, want ErrOKFInvalid", err)
	}
}

func TestOKFCodeHashStaleness(t *testing.T) {
	entry := OKFEntry{
		ID:       "okf-hash-1",
		CodeHash: "abc123",
		Status:   OKFStatusActive,
	}
	if IsOKFCodeHashStale(entry, "abc123") {
		t.Fatal("matching code_hash reported stale")
	}
	if !IsOKFCodeHashStale(entry, "def456") {
		t.Fatal("mismatched code_hash not reported stale")
	}
	if IsOKFCodeHashStale(entry, "") {
		t.Fatal("empty current hash reported stale")
	}
	if IsOKFCodeHashStale(OKFEntry{ID: "no-anchor", Status: OKFStatusActive}, "def456") {
		t.Fatal("entry without code_hash reported stale")
	}

	staled := ApplyOKFStaleness(entry, "def456")
	if staled.Status != OKFStatusStale {
		t.Fatalf("ApplyOKFStaleness active status = %q, want stale", staled.Status)
	}
	unchanged := ApplyOKFStaleness(entry, "abc123")
	if unchanged.Status != OKFStatusActive {
		t.Fatalf("ApplyOKFStaleness matching status = %q, want active", unchanged.Status)
	}
	pending := OKFEntry{ID: "okf-p", CodeHash: "abc123", Status: OKFStatusPending}
	if got := ApplyOKFStaleness(pending, "def456"); got.Status != OKFStatusPending {
		t.Fatalf("ApplyOKFStaleness pending status = %q, want pending", got.Status)
	}
}

func FuzzParseOKFEntry(f *testing.F) {
	f.Add([]byte("---\nid: okf-1\nportal: demo\nstatus: active\ntrust_level: operator\n---\n# Title\nBody\n"))
	f.Add([]byte("---\nid: okf-2\nsupersedes: okf-1\ncode_hash: deadbeef\n---\n"))
	f.Add([]byte("not frontmatter"))
	f.Add([]byte("---\n: invalid\n---\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		entry, err := ParseOKFEntry(data)
		if err != nil {
			return
		}
		if strings.TrimSpace(entry.ID) == "" {
			t.Fatalf("parsed empty ID from %q", data)
		}
		reencoded, err := FormatOKFEntry(entry)
		if err != nil {
			t.Fatalf("FormatOKFEntry failed on parsed entry: %v", err)
		}
		reparsed, err := ParseOKFEntry(reencoded)
		if err != nil {
			t.Fatalf("reparse failed: %v", err)
		}
		if reparsed.ID != entry.ID || reparsed.Status != entry.Status || reparsed.TrustLevel != entry.TrustLevel {
			t.Fatalf("fuzz round-trip drift: got %+v, want %+v", reparsed, entry)
		}
	})
}
