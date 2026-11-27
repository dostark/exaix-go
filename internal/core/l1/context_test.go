//layercheck:host-test writes context files in temporary directories to compare the real source with the fake

package l1_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

type contextFileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	MtimeMs int64  `json:"mtime_ms"`
}

type contextInput struct {
	ID     string `json:"id"`
	Config struct {
		MaxTokens          float64 `json:"max_tokens"`
		SafetyMargin       float64 `json:"safety_margin"`
		TruncationStrategy string  `json:"truncation_strategy"`
		PerFileTokenCap    *int64  `json:"per_file_token_cap"`
		IsLocalAgent       bool    `json:"is_local_agent"`
	} `json:"config"`
	Files     []contextFileInput `json:"files"`
	Requested []string           `json:"requested"`
}

type contextObservation struct {
	Content        string   `json:"content"`
	Warnings       []string `json:"warnings"`
	TotalTokens    int64    `json:"totalTokens"`
	IncludedFiles  []string `json:"includedFiles"`
	SkippedFiles   []string `json:"skippedFiles"`
	TruncatedFiles []string `json:"truncatedFiles"`
}

func (c contextInput) config() l1.ContextConfig {
	perFileCap := int64(0)
	if c.Config.PerFileTokenCap != nil {
		perFileCap = *c.Config.PerFileTokenCap
	}
	return l1.ContextConfig{
		MaxTokens: c.Config.MaxTokens, SafetyMargin: c.Config.SafetyMargin,
		Strategy:        l1.ContextStrategy(c.Config.TruncationStrategy),
		PerFileTokenCap: perFileCap, IsLocalAgent: c.Config.IsLocalAgent,
	}
}

// fakeContextFiles is an in-memory file tree. A read of an unknown path fails like a missing file.
type fakeContextFiles struct {
	files map[string]contextFileInput
	reads []string
}

func newFakeContextFiles(files []contextFileInput) *fakeContextFiles {
	fake := &fakeContextFiles{files: map[string]contextFileInput{}}
	for _, file := range files {
		fake.files[file.Path] = file
	}
	return fake
}

func (f *fakeContextFiles) ReadContextFile(_ context.Context, path string) ([]byte, time.Time, error) {
	f.reads = append(f.reads, path)
	file, found := f.files[path]
	if !found {
		return nil, time.Time{}, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	return []byte(file.Content), time.UnixMilli(file.MtimeMs), nil
}

func contextCaseIDs(t *testing.T) []string {
	t.Helper()
	entries, err := referenceFiles.ReadDir("testdata/reference")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "context-") {
			ids = append(ids, entry.Name())
		}
	}
	if len(ids) == 0 {
		t.Fatal("the reference lists no context case")
	}
	return ids
}

func compareContext(t *testing.T, got l1.ContextLoadResult, want contextObservation) {
	t.Helper()
	if got.Content != want.Content {
		t.Errorf("content\n got  %q\n want %q", got.Content, want.Content)
	}
	if !slices.Equal(got.Warnings, want.Warnings) || got.TotalTokens != want.TotalTokens ||
		!slices.Equal(got.IncludedFiles, want.IncludedFiles) || !slices.Equal(got.SkippedFiles, want.SkippedFiles) ||
		!slices.Equal(got.TruncatedFiles, want.TruncatedFiles) {
		t.Errorf("summary\n got  %+v\n want %+v", got, want)
	}
}

func treeDigest(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			tree[relative] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		tree[relative] = hex.EncodeToString(sum[:]) + info.ModTime().UTC().String()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func writeContextTree(t *testing.T, files []contextFileInput) string {
	t.Helper()
	dir := t.TempDir()
	for _, file := range files {
		path := filepath.Join(dir, file.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.Content), 0o600); err != nil {
			t.Fatal(err)
		}
		stamp := time.UnixMilli(file.MtimeMs)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestContextLoaderMatchesBudgetAndAfterTree(t *testing.T) {
	for _, id := range contextCaseIDs(t) {
		t.Run(id, func(t *testing.T) {
			input := readCase[contextInput](t, id, "input.json")
			want := readCase[contextObservation](t, id, "observation.json")
			fake := newFakeContextFiles(input.Files)
			var got l1.ContextLoadResult
			got, err := l1.LoadContext(t.Context(), fake, input.config(), input.Requested)
			if err != nil {
				t.Fatal(err)
			}
			compareContext(t, got, want)

			dir := writeContextTree(t, input.Files)
			before := treeDigest(t, dir)
			source, err := platform.OpenContextFileSource(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = source.Close() })
			fromDisk, err := l1.LoadContext(t.Context(), source, input.config(), input.Requested)
			if err != nil {
				t.Fatal(err)
			}
			compareContext(t, fromDisk, want)
			if after := treeDigest(t, dir); !mapsEqual(before, after) {
				t.Error("the loader changed the tree")
			}
		})
	}
}

func mapsEqual(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func TestContextLoaderKeepsStableOrderForEqualSizes(t *testing.T) {
	files := []contextFileInput{{Path: "b.txt", Content: "bbbb"}, {Path: "a.txt", Content: "aaaa"}}
	cfg := l1.ContextConfig{MaxTokens: 100, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst}
	got, err := l1.LoadContext(t.Context(), newFakeContextFiles(files), cfg, []string{"b.txt", "a.txt"})
	if err != nil || !slices.Equal(got.IncludedFiles, []string{"b.txt", "a.txt"}) {
		t.Fatalf("included = %v, %v, want the request order for equal sizes", got.IncludedFiles, err)
	}
}

func TestContextLoaderNeverCutsAUnicodeScalarInHalf(t *testing.T) {
	files := []contextFileInput{{Path: "mixed.txt", Content: "abc😀def"}}
	cfg := l1.ContextConfig{
		MaxTokens: 100, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst, PerFileTokenCap: 1,
	}
	got, err := l1.LoadContext(t.Context(), newFakeContextFiles(files), cfg, []string{"mixed.txt"})
	if err != nil {
		t.Fatal(err)
	}
	cutBeforePair := strings.Contains(got.Content, "\nabc\n") && !strings.Contains(got.Content, "😀")
	if !utf8.ValidString(got.Content) || !cutBeforePair {
		t.Errorf("content = %q, want the cut before the pair that would straddle the cap", got.Content)
	}
}

func TestContextLoaderReportsFilesItCannotReadWithoutReadingThem(t *testing.T) {
	files := []contextFileInput{{Path: "ok.txt", Content: "fine"}, {Path: "bad.txt", Content: "ab\xffcd"}}
	fake := newFakeContextFiles(files)
	cfg := l1.ContextConfig{MaxTokens: 100, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst}
	got, err := l1.LoadContext(t.Context(), fake, cfg, []string{"ok.txt", "bad.txt", "../escape.txt", "absent.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.IncludedFiles, []string{"ok.txt"}) {
		t.Errorf("included = %v, want only the readable file", got.IncludedFiles)
	}
	failed := map[string]string{}
	for _, failure := range got.Failed {
		failed[failure.Path] = string(failure.Reason)
	}
	want := map[string]string{
		"bad.txt": "invalid_utf8", "../escape.txt": "invalid_path", "absent.txt": "unreadable",
	}
	for path, reason := range want {
		if failed[path] != reason {
			t.Errorf("failure of %q = %q, want %q (all: %v)", path, failed[path], reason, failed)
		}
	}
	if slices.Contains(fake.reads, "../escape.txt") {
		t.Error("the loader asked the reader for a path that leaves the root")
	}
}

func TestContextLoaderBoundsTheFileCountAlsoForALocalAgent(t *testing.T) {
	paths := make([]string, l1.MaxContextFiles+1)
	for index := range paths {
		paths[index] = "f.txt"
	}
	for _, local := range []bool{false, true} {
		cfg := l1.ContextConfig{MaxTokens: 100, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst, IsLocalAgent: local}
		fake := newFakeContextFiles(nil)
		if _, err := l1.LoadContext(t.Context(), fake, cfg, paths); !errors.Is(err, l1.ErrContextTooManyFiles) {
			t.Errorf("local %v: error = %v, want the file count rejection", local, err)
		}
		if len(fake.reads) != 0 {
			t.Errorf("local %v: %d files were read before the rejection", local, len(fake.reads))
		}
	}
}

func TestContextLoaderRejectsAnInvalidConfiguration(t *testing.T) {
	base := l1.ContextConfig{MaxTokens: 100, SafetyMargin: 0.8, Strategy: l1.ContextSmallestFirst}
	tests := map[string]func(c *l1.ContextConfig){
		"unknown strategy":      func(c *l1.ContextConfig) { c.Strategy = "newest-first" },
		"empty strategy":        func(c *l1.ContextConfig) { c.Strategy = "" },
		"zero max tokens":       func(c *l1.ContextConfig) { c.MaxTokens = 0 },
		"negative max tokens":   func(c *l1.ContextConfig) { c.MaxTokens = -1 },
		"negative margin":       func(c *l1.ContextConfig) { c.SafetyMargin = -0.1 },
		"margin above one":      func(c *l1.ContextConfig) { c.SafetyMargin = 1.5 },
		"negative per file cap": func(c *l1.ContextConfig) { c.PerFileTokenCap = -1 },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := base
			change(&cfg)
			_, err := l1.LoadContext(t.Context(), newFakeContextFiles(nil), cfg, nil)
			if !errors.Is(err, l1.ErrInvalidContextConfig) {
				t.Fatalf("error = %v, want ErrInvalidContextConfig", err)
			}
		})
	}
}

func TestLoadContextRejectsOverflowingTokenBounds(t *testing.T) {
	const overflowTokens = 1e19
	cases := map[string]l1.ContextConfig{
		"overflow max tokens": {
			MaxTokens: overflowTokens, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst,
		},
		"overflow per file cap": {
			MaxTokens: 100, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst, PerFileTokenCap: 1 << 61,
		},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := l1.LoadContext(t.Context(), newFakeContextFiles(nil), cfg, nil)
			if !errors.Is(err, l1.ErrInvalidContextConfig) {
				t.Fatalf("LoadContext() error = %v; want ErrInvalidContextConfig", err)
			}
		})
	}
}

func TestLoadContextRejectsNilReader(t *testing.T) {
	cfg := l1.ContextConfig{MaxTokens: 100, SafetyMargin: 1, Strategy: l1.ContextSmallestFirst}
	if _, err := l1.LoadContext(t.Context(), nil, cfg, []string{"a.txt"}); err == nil {
		t.Fatal("LoadContext(nil reader) succeeded; want error")
	}
}
