//layercheck:host-test reads real fragment files and links in a temporary directory

package l1_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fakeFragments struct {
	files map[string]string
	reads []string
}

func (f *fakeFragments) ScopeKey() string { return "fake-fragments" }

func (f *fakeFragments) ReadFragment(_ context.Context, name string) ([]byte, error) {
	f.reads = append(f.reads, name)
	content, found := f.files[name]
	if !found {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return []byte(content), nil
}

func expand(t *testing.T, fragments l1.BlueprintFragmentSource, prompt string) l1.FragmentExpansion {
	t.Helper()
	got, err := l1.ExpandBlueprintFragments(t.Context(), fragments, prompt)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func expandError(t *testing.T, fragments l1.BlueprintFragmentSource, prompt string) l1.FragmentRejectionKind {
	t.Helper()
	_, err := l1.ExpandBlueprintFragments(t.Context(), fragments, prompt)
	var rejected *l1.FragmentError
	if !errors.As(err, &rejected) {
		t.Fatalf("error = %v, want a fragment rejection", err)
	}
	return rejected.Category
}

func TestBlueprintFragmentsRespectScopeAndBudget(t *testing.T) {
	t.Run("nested output", checkNestedFragments)
	t.Run("missing and cyclic markers", checkFragmentMarkers)
	t.Run("depth limit", checkFragmentDepth)
	t.Run("occurrence limit", checkFragmentOccurrences)
	t.Run("source bytes", checkFragmentSourceBytes)
	t.Run("expanded bytes", checkFragmentExpandedBytes)
	t.Run("hostile names", checkFragmentNames)
	t.Run("absent facet", checkFragmentUnavailable)
}

func checkNestedFragments(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{
		"one": "[1 {{include:two}}]", "two": "[2]",
	}}
	got := expand(t, fragments, "A {{include:one}} Z")
	if got.Prompt != "A [1 [2]] Z" || len(got.Warnings) != 0 {
		t.Fatalf("got %+v, want the nested prompt and no warning", got)
	}
}

func checkFragmentMarkers(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{"loop": "before {{include:loop}} after"}}
	got := expand(t, fragments, "{{include:absent}} {{include:loop}}")
	if got.Prompt != "{{include:absent}} before {{include:loop}} after" {
		t.Errorf("got %q, want both markers kept", got.Prompt)
	}
	if len(got.Warnings) != 2 || !strings.Contains(got.Warnings[0], "absent") ||
		!strings.Contains(got.Warnings[1], "loop") {
		t.Errorf("warnings = %v, want one missing and one cyclic warning", got.Warnings)
	}
}

func checkFragmentDepth(t *testing.T) {
	files := map[string]string{}
	for index := range l1.MaxFragmentDepth + 1 {
		next := index + 1
		files[fragmentName(index)] = "{{include:" + fragmentName(next) + "}}"
	}
	files[fragmentName(l1.MaxFragmentDepth+1)] = "end"
	prompt := "{{include:" + fragmentName(0) + "}}"
	got, err := l1.ExpandBlueprintFragments(t.Context(), &fakeFragments{files: files}, prompt)
	if err == nil {
		t.Fatalf("no error, prompt=%q warnings=%v names=%v", got.Prompt, got.Warnings, files)
	}
	var rejected *l1.FragmentError
	if !errors.As(err, &rejected) || rejected.Category != l1.FragmentTooDeep {
		t.Fatalf("got %v, want too_deep", err)
	}
}

func fragmentName(index int) string {
	return "f" + strings.Repeat("x", index+1)
}

func checkFragmentOccurrences(t *testing.T) {
	prompt := strings.Repeat("{{include:a}} ", l1.MaxFragmentOccurrences+1)
	if got := expandError(t, &fakeFragments{files: map[string]string{"a": "A"}}, prompt); got != l1.FragmentTooMany {
		t.Fatalf("got %q, want too_many", got)
	}
}

func checkFragmentSourceBytes(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{"big": strings.Repeat("a", schemas.MaxDocumentBytes+1)}}
	if got := expandError(t, fragments, "{{include:big}}"); got != l1.FragmentTooLarge {
		t.Fatalf("got %q, want too_large", got)
	}
}

func checkFragmentExpandedBytes(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{"big": strings.Repeat("a", schemas.MaxDocumentBytes)}}
	if got := expandError(t, fragments, "x{{include:big}}"); got != l1.FragmentTooLarge {
		t.Fatalf("got %q, want too_large", got)
	}
}

func TestBlueprintFragmentsAcceptsTheExactBoundaries(t *testing.T) {
	t.Run("depth", func(t *testing.T) {
		files := map[string]string{}
		for index := range l1.MaxFragmentDepth - 1 {
			files[fragmentName(index)] = "{{include:" + fragmentName(index+1) + "}}"
		}
		leaf := fragmentName(l1.MaxFragmentDepth - 1)
		files[leaf] = "end"
		prompt := "{{include:" + fragmentName(0) + "}}"
		fragments := &fakeFragments{files: files}
		if got := expand(t, fragments, prompt).Prompt; got != "end" {
			t.Errorf("prompt at maximum depth = %q", got)
		}
		files[leaf] = "{{include:extra}}"
		files["extra"] = "end"
		if got := expandError(t, fragments, prompt); got != l1.FragmentTooDeep {
			t.Errorf("depth beyond the limit: got %q, want too_deep", got)
		}
	})
	t.Run("occurrences", func(t *testing.T) {
		fragments := &fakeFragments{files: map[string]string{"a": "A"}}
		marker := "{{include:a}}"
		prompt := strings.Repeat(marker, l1.MaxFragmentOccurrences)
		if got := expand(t, fragments, prompt).Prompt; got != strings.Repeat("A", l1.MaxFragmentOccurrences) {
			t.Errorf("prompt at maximum occurrences = %q", got)
		}
		if got := expandError(t, fragments, prompt+marker); got != l1.FragmentTooMany {
			t.Errorf("occurrences beyond the limit: got %q, want too_many", got)
		}
	})
	t.Run("prompt bytes", func(t *testing.T) {
		content := strings.Repeat("a", schemas.MaxDocumentBytes)
		fragments := &fakeFragments{files: map[string]string{"big": content}}
		if got := expand(t, fragments, "{{include:big}}").Prompt; got != content {
			t.Errorf("prompt at maximum bytes has %d bytes", len(got))
		}
		if got := expandError(t, fragments, "x{{include:big}}"); got != l1.FragmentTooLarge {
			t.Errorf("bytes beyond the limit: got %q, want too_large", got)
		}
	})
}

func TestBlueprintFragmentsCountsNestedBytesOnce(t *testing.T) {
	const nestedMarker = "{{include:inner}}"
	content := strings.Repeat("a", schemas.MaxDocumentBytes-len(nestedMarker))
	fragments := &fakeFragments{files: map[string]string{"outer": nestedMarker, "inner": content}}
	if got := expand(t, fragments, "{{include:outer}}").Prompt; got != content {
		t.Errorf("nested prompt has %d bytes, want %d", len(got), len(content))
	}
}

func checkFragmentNames(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{"ok": "A"}}
	names := []string{"../secret", "/etc/passwd", "a\\b", "a/./b", "a//b", "C:secret", "a b", "."}
	for _, name := range names {
		if got := expandError(t, fragments, "{{include:"+name+"}}"); got != l1.FragmentInvalidName {
			t.Errorf("name %q: got %q, want invalid_name", name, got)
		}
	}
	if len(fragments.reads) != 0 {
		t.Fatalf("reads = %v, want no read before a hostile name is rejected", fragments.reads)
	}
}

func checkFragmentUnavailable(t *testing.T) {
	if got := expandError(t, nil, "{{include:a}}"); got != l1.FragmentUnavailable {
		t.Fatalf("got %q, want unavailable", got)
	}
}

func TestBlueprintFragmentsRejectRealLinksAndOutOfScopeReads(t *testing.T) {
	root := t.TempDir()
	fragmentsDir := filepath.Join(root, "Blueprints", "Fragments")
	if err := os.MkdirAll(filepath.Join(fragmentsDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.md")
	if err := os.WriteFile(outside, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(fragmentsDir, "shared.md")
	if err := os.WriteFile(shared, []byte("shared {{include:nested/deep}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fragmentsDir, "nested", "deep.md"), []byte("deep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(fragmentsDir, "link.md")); err != nil {
		t.Fatal(err)
	}
	source, err := platform.OpenFragmentSource(fragmentsDir, "tenant-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	if got := expand(t, source, "{{include:shared}}"); got.Prompt != "shared deep" {
		t.Errorf("got %q, want the nested real fragment", got.Prompt)
	}
	if got := expandError(t, source, "{{include:link}}"); got != l1.FragmentUnreadable {
		t.Errorf("got %q, want a refused link", got)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "SECRET" {
		t.Fatalf("outside bytes = %q, %v; want unchanged", data, err)
	}
}

func TestBlueprintLoaderExpandsOnlyYamlFragments(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{"shared": "Shared."}}
	sources := map[string]*memorySource{
		"yaml": {key: "yaml", files: map[string]string{"agent": "---\nname: A\n---\nBefore {{include:shared}} after"}},
		"plain": {
			key: "plain", files: map[string]string{"agent": "# Plain\n\nPrompt with {{include:shared}} text."},
		},
	}
	got, err := l1.LoadBlueprintWithFragments(t.Context(), sources["yaml"], fragments, "agent", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.SystemPrompt != "Before Shared. after" || len(got.Warnings) != 0 {
		t.Errorf("got %+v, want the expanded YAML prompt", got)
	}
	plain, err := l1.LoadBlueprintWithFragments(t.Context(), sources["plain"], fragments, "agent", "")
	if err != nil {
		t.Fatal(err)
	}
	if plain.SystemPrompt != "# Plain\n\nPrompt with {{include:shared}} text." {
		t.Errorf("plain prompt = %q, want the marker kept", plain.SystemPrompt)
	}
	_, closedErr := l1.LoadBlueprint(t.Context(), sources["yaml"], "agent", "")
	if !errors.As(closedErr, new(*l1.BlueprintRejectedError)) {
		t.Fatalf("error = %v, want the closed behavior without a facet", closedErr)
	}
}

func TestBlueprintFragmentsRejectsInvalidUTF8(t *testing.T) {
	fragments := &fakeFragments{files: map[string]string{"bad": string([]byte{0xff, 0xfe, 'x'})}}
	if got := expandError(t, fragments, "{{include:bad}}"); got != l1.FragmentUnreadable {
		t.Fatalf("expandError() = %q; want %q", got, l1.FragmentUnreadable)
	}
}
