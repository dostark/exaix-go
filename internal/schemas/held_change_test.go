package schemas

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	testHeldRunID     = leaf.RunID("run-held-1")
	testHeldAttemptID = "11111111-2222-4333-8444-555555555555"
	testHeldKeptDir   = "/tmp/exaix-attempt-held-1"
	testHeldDigest    = leaf.Digest("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
)

func validHeldChangeDescriptor() HeldChangeDescriptor {
	return HeldChangeDescriptor{
		SchemaVersion:  1,
		RunID:          testHeldRunID,
		AttemptID:      testHeldAttemptID,
		KeptDir:        testHeldKeptDir,
		ManifestDigest: testHeldDigest,
		ChangedPaths:   []string{"a.txt", "dir/b.txt"},
	}
}

func TestHeldChangeDescriptorStrictDecode(t *testing.T) {
	t.Parallel()

	descriptor := validHeldChangeDescriptor()
	encoded, err := EncodeHeldChangeDescriptor(descriptor)
	if err != nil {
		t.Fatalf("EncodeHeldChangeDescriptor: %v", err)
	}
	wantJSON := `{"schema_version":1,"run_id":"` + string(testHeldRunID) + `",` +
		`"attempt_id":"` + testHeldAttemptID + `","kept_dir":"` + testHeldKeptDir + `",` +
		`"manifest_digest":"` + string(testHeldDigest) + `","changed_paths":["a.txt","dir/b.txt"]}`
	if string(encoded) != wantJSON {
		t.Fatalf("encoded = %s, want %s", encoded, wantJSON)
	}
	decoded, err := DecodeHeldChangeDescriptor(encoded, DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeHeldChangeDescriptor: %v", err)
	}
	if !reflect.DeepEqual(decoded, descriptor) {
		t.Fatalf("decoded = %+v, want %+v", decoded, descriptor)
	}
	reencoded, err := EncodeHeldChangeDescriptor(decoded)
	if err != nil || string(reencoded) != string(encoded) {
		t.Fatalf("reencoded = %s, %v; want %s", reencoded, err, encoded)
	}

	assertHeldChangeExactBounds(t)
	assertHeldChangeEncodeRefusals(t)
	assertHeldChangeDecodeRefusals(t, wantJSON)
}

func assertHeldChangeExactBounds(t *testing.T) {
	t.Helper()

	maxPaths := make([]string, MaxHeldChangePaths)
	for index := range maxPaths {
		maxPaths[index] = fmt.Sprintf("p%05d", index)
	}
	atCount := validHeldChangeDescriptor()
	atCount.ChangedPaths = maxPaths
	encoded, err := EncodeHeldChangeDescriptor(atCount)
	if err != nil {
		t.Fatalf("exact MaxHeldChangePaths encode failed: %v", err)
	}
	if decoded, decodeErr := DecodeHeldChangeDescriptor(encoded, DefaultLimits()); decodeErr != nil ||
		len(decoded.ChangedPaths) != MaxHeldChangePaths {
		t.Fatalf("exact MaxHeldChangePaths decode = %d, %v", len(decoded.ChangedPaths), decodeErr)
	}

	atBytes := buildDescriptorAtExactByteSize(t, MaxHeldChangeBytes)
	rawExact, err := EncodeHeldChangeDescriptor(atBytes)
	if err != nil || len(rawExact) != MaxHeldChangeBytes {
		t.Fatalf("exact MaxHeldChangeBytes encode len=%d, err=%v", len(rawExact), err)
	}
	if _, err := DecodeHeldChangeDescriptor(rawExact, DefaultLimits()); err != nil {
		t.Fatalf("exact MaxHeldChangeBytes decode failed: %v", err)
	}
	overBytes := append(append([]byte(nil), rawExact...), ' ')
	if _, err := DecodeHeldChangeDescriptor(overBytes, DefaultLimits()); err == nil {
		t.Error("DecodeHeldChangeDescriptor accepted document over MaxHeldChangeBytes")
	}
	largerLimits := Limits{MaxDocumentBytes: MaxHeldChangeBytes * 2, MaxCollectionEntries: MaxHeldChangePaths * 2}
	if _, err := DecodeHeldChangeDescriptor(overBytes, largerLimits); err == nil {
		t.Error("DecodeHeldChangeDescriptor bypassed MaxHeldChangeBytes with larger caller limits")
	}
	tighter := Limits{MaxDocumentBytes: 128, MaxCollectionEntries: 1}
	if _, err := DecodeHeldChangeDescriptor(rawExact, tighter); err == nil {
		t.Error("DecodeHeldChangeDescriptor ignored tighter caller limits")
	}
}

func buildDescriptorAtExactByteSize(t *testing.T, target int) HeldChangeDescriptor {
	t.Helper()
	base := validHeldChangeDescriptor()
	base.ChangedPaths = []string{}
	emptyRaw, err := EncodeHeldChangeDescriptor(base)
	if err != nil {
		t.Fatal(err)
	}
	// Each path entry adds `"` + path + `"` plus `,` after the first.
	remaining := target - len(emptyRaw)
	paths := make([]string, 0, 2000)
	index := 0
	for remaining > 0 {
		overhead := 2 // quotes
		if len(paths) > 0 {
			overhead++ // comma
		}
		pathLen := min(remaining-overhead, leaf.MaxPortalPathBytes)
		if remaining-overhead > leaf.MaxPortalPathBytes && remaining-overhead-leaf.MaxPortalPathBytes < 10 {
			pathLen = leaf.MaxPortalPathBytes - 16
		}
		prefix := fmt.Sprintf("f%04d/", index)
		pad := pathLen - len(prefix)
		if pad < 1 {
			t.Fatalf("cannot fit remaining %d bytes at index %d", remaining, index)
		}
		paths = append(paths, prefix+strings.Repeat("a", pad))
		remaining -= overhead + pathLen
		index++
	}
	base.ChangedPaths = paths
	return base
}

func assertHeldChangeEncodeRefusals(t *testing.T) {
	t.Helper()
	overPaths := make([]string, MaxHeldChangePaths+1)
	for index := range overPaths {
		overPaths[index] = fmt.Sprintf("p%05d", index)
	}
	overBytes := buildDescriptorAtExactByteSize(t, MaxHeldChangeBytes)
	overBytes.ChangedPaths = append(overBytes.ChangedPaths, "z/extra")
	cases := map[string]func(*HeldChangeDescriptor){
		"wrong version":        func(d *HeldChangeDescriptor) { d.SchemaVersion = 2 },
		"zero version":         func(d *HeldChangeDescriptor) { d.SchemaVersion = 0 },
		"invalid run id":       func(d *HeldChangeDescriptor) { d.RunID = "../bad" },
		"empty attempt id":     func(d *HeldChangeDescriptor) { d.AttemptID = "" },
		"control attempt id":   func(d *HeldChangeDescriptor) { d.AttemptID = "id\nline" },
		"invalid utf8 attempt": func(d *HeldChangeDescriptor) { d.AttemptID = string([]byte{0xff}) },
		"empty kept dir":       func(d *HeldChangeDescriptor) { d.KeptDir = "" },
		"oversized kept dir": func(d *HeldChangeDescriptor) {
			d.KeptDir = "/" + strings.Repeat("a", leaf.MaxPortalPathBytes)
		},
		"control kept dir": func(d *HeldChangeDescriptor) { d.KeptDir = "/tmp/a\x00b" },
		"invalid utf8 dir": func(d *HeldChangeDescriptor) { d.KeptDir = "/tmp/" + string([]byte{0xff}) },
		"invalid digest":   func(d *HeldChangeDescriptor) { d.ManifestDigest = "not-a-digest" },
		"unsorted paths":   func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{"b.txt", "a.txt"} },
		"duplicate paths":  func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{"a.txt", "a.txt"} },
		"empty path":       func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{""} },
		"oversized path": func(d *HeldChangeDescriptor) {
			d.ChangedPaths = []string{strings.Repeat("x", leaf.MaxPortalPathBytes+1)}
		},
		"control in path":   func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{"a\tb.txt"} },
		"bidi in path":      func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{"a\u202eb.txt"} },
		"line sep in path":  func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{"a\u2028b.txt"} },
		"invalid utf8 path": func(d *HeldChangeDescriptor) { d.ChangedPaths = []string{string([]byte{0xff})} },
		"over max paths":    func(d *HeldChangeDescriptor) { d.ChangedPaths = overPaths },
		"over max bytes":    func(d *HeldChangeDescriptor) { *d = overBytes },
	}
	for name, mutate := range cases {
		t.Run("encode/"+name, func(t *testing.T) {
			t.Parallel()
			descriptor := validHeldChangeDescriptor()
			mutate(&descriptor)
			if _, err := EncodeHeldChangeDescriptor(descriptor); err == nil {
				t.Errorf("EncodeHeldChangeDescriptor accepted %s", name)
			}
		})
	}
}

func assertHeldChangeDecodeRefusals(t *testing.T, validJSON string) {
	t.Helper()
	overPaths := make([]string, MaxHeldChangePaths+1)
	for index := range overPaths {
		overPaths[index] = fmt.Sprintf(`"p%05d"`, index)
	}
	overPathsJSON := `{"schema_version":1,"run_id":"` + string(testHeldRunID) + `",` +
		`"attempt_id":"` + testHeldAttemptID + `","kept_dir":"` + testHeldKeptDir + `",` +
		`"manifest_digest":"` + string(testHeldDigest) + `","changed_paths":[` +
		strings.Join(overPaths, ",") + `]}`
	missingKeyJSON := `{"schema_version":1,"run_id":"run-held-1","attempt_id":"` +
		testHeldAttemptID + `","kept_dir":"/tmp/k","manifest_digest":"` + string(testHeldDigest) + `"}`
	duplicateKeyJSON := `{"schema_version":1,"schema_version":1,"run_id":"run-held-1","attempt_id":"` +
		testHeldAttemptID + `","kept_dir":"/tmp/k","manifest_digest":"` +
		string(testHeldDigest) + `","changed_paths":[]}`
	wrongTypeJSON := strings.Replace(
		validJSON, `"changed_paths":["a.txt","dir/b.txt"]`, `"changed_paths":"a.txt"`, 1,
	)
	cases := map[string][]byte{
		"unknown key":     []byte(strings.TrimSuffix(validJSON, "}") + `,"extra":1}`),
		"missing key":     []byte(missingKeyJSON),
		"duplicate key":   []byte(duplicateKeyJSON),
		"wrong version":   []byte(strings.Replace(validJSON, `"schema_version":1`, `"schema_version":2`, 1)),
		"wrong type":      []byte(wrongTypeJSON),
		"invalid utf8":    append([]byte(validJSON[:10]), 0xff, '}'),
		"control char":    []byte(strings.Replace(validJSON, `"/tmp/exaix-attempt-held-1"`, `"/tmp/a\u0007b"`, 1)),
		"unsorted paths":  []byte(strings.Replace(validJSON, `["a.txt","dir/b.txt"]`, `["dir/b.txt","a.txt"]`, 1)),
		"duplicate paths": []byte(strings.Replace(validJSON, `["a.txt","dir/b.txt"]`, `["a.txt","a.txt"]`, 1)),
		"over max paths":  []byte(overPathsJSON),
		"null paths":      []byte(strings.Replace(validJSON, `["a.txt","dir/b.txt"]`, `null`, 1)),
	}
	for name, raw := range cases {
		t.Run("decode/"+name, func(t *testing.T) {
			t.Parallel()
			if _, err := DecodeHeldChangeDescriptor(raw, DefaultLimits()); err == nil {
				t.Errorf("DecodeHeldChangeDescriptor accepted %s", name)
			}
		})
	}
}

func TestFixHeldChangeDescriptorContainment(t *testing.T) {
	t.Parallel()

	depthAtCap := strings.Repeat("d/", 63) + "f"
	atCap := validHeldChangeDescriptor()
	atCap.ChangedPaths = []string{depthAtCap}
	if raw, err := EncodeHeldChangeDescriptor(atCap); err != nil {
		t.Fatalf("EncodeHeldChangeDescriptor depth=64 failed: %v", err)
	} else if _, err := DecodeHeldChangeDescriptor(raw, DefaultLimits()); err != nil {
		t.Fatalf("DecodeHeldChangeDescriptor depth=64 failed: %v", err)
	}

	validRaw, err := EncodeHeldChangeDescriptor(validHeldChangeDescriptor())
	if err != nil {
		t.Fatal(err)
	}
	validJSON := string(validRaw)
	depthOverCap := strings.Repeat("d/", 64) + "f"
	upperAttemptID := "11111111-2222-4333-8444-55555555555A"
	cases := map[string]string{
		"non-uuid attempt_id":     strings.Replace(validJSON, testHeldAttemptID, "not-a-uuid", 1),
		"traversal attempt_id":    strings.Replace(validJSON, testHeldAttemptID, "../escape", 1),
		"uppercase attempt_id":    strings.Replace(validJSON, testHeldAttemptID, upperAttemptID, 1),
		"short attempt_id":        strings.Replace(validJSON, testHeldAttemptID, testHeldAttemptID[:35], 1),
		"relative kept_dir":       strings.Replace(validJSON, testHeldKeptDir, "relative/dir", 1),
		"unclean kept_dir":        strings.Replace(validJSON, testHeldKeptDir, "/tmp/a/../b", 1),
		"double-slash kept_dir":   strings.Replace(validJSON, testHeldKeptDir, "/tmp//a", 1),
		"trailing-slash kept_dir": strings.Replace(validJSON, testHeldKeptDir, "/tmp/a/", 1),
		"root kept_dir":           strings.Replace(validJSON, testHeldKeptDir, "/", 1),
		"backslash kept_dir":      strings.Replace(validJSON, testHeldKeptDir, `/tmp\\a`, 1),
		"abs changed_path":        strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"/etc/passwd"`, 1),
		"trailing slash path":     strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"dir/"`, 1),
		"backslash path":          strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"dir\\file"`, 1),
		"empty segment path":      strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"a//b"`, 1),
		"dot segment path":        strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"./a.txt"`, 1),
		"dotdot segment path":     strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"../escape"`, 1),
		"nested dotdot path":      strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"a/../b"`, 1),
		"over depth cap path":     strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"`+depthOverCap+`"`, 1),
		"dotgit path":             strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `".git/config"`, 1),
		"upper dotgit path":       strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `".GIT/HEAD"`, 1),
		"trailing dot dotgit":     strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"dir/.git./x"`, 1),
		"git shortname path":      strings.Replace(validJSON, `"a.txt","dir/b.txt"`, `"GIT~1/x"`, 1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := DecodeHeldChangeDescriptor([]byte(raw), DefaultLimits()); err == nil {
				t.Errorf("DecodeHeldChangeDescriptor accepted %s", name)
			}
		})
	}
}

func TestValidHeldChangeKeptDir(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		testHeldKeptDir: true,
		"":              false,
		"/":             false,
		"relative/dir":  false,
		"/tmp/a/../b":   false,
		"/tmp/a/":       false,
		`/tmp/a\b`:      false,
		"/tmp/a\x00b":   false,
		"/" + strings.Repeat("a", leaf.MaxPortalPathBytes): false,
	}
	for dir, want := range cases {
		if got := ValidHeldChangeKeptDir(dir); got != want {
			t.Errorf("ValidHeldChangeKeptDir(%q) = %t, want %t", dir, got, want)
		}
	}
}
