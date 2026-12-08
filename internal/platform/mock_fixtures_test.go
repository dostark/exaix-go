package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
)

const fixturesDir = "fixtures"

func fixtureJSON(response string) string {
	return `{"promptHash":"0011223344556677","promptPreview":"p","response":"` + response + `","model":"m",` +
		`"tokens":{"input":1,"output":2},"recordedAt":"2026-12-01T00:00:00.000Z"}`
}

func testFixtureLimits() platform.MockFixtureLimits {
	return platform.MockFixtureLimits{MaxFiles: 8, MaxBytes: 1024, MaxTotalBytes: 1 << 20}
}

// fixtureWorkspace writes a workspace with a fixture directory and a fixture file outside the root.
func fixtureWorkspace(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "workspace")
	outside = filepath.Join(base, "outside")
	writeTree(t, root, map[string]string{
		"fixtures/b.json": fixtureJSON("second"), "fixtures/a.json": fixtureJSON("first"),
		"fixtures/notes.txt": "x", "fixtures/nested/c.json": fixtureJSON("nested"),
	})
	writeTree(t, outside, map[string]string{"z.json": fixtureJSON("escaped")})
	return root, outside
}

func responsesOf(fixtures []l0.MockFixture) string {
	responses := make([]string, 0, len(fixtures))
	for _, fixture := range fixtures {
		responses = append(responses, fixture.Response)
	}
	return strings.Join(responses, ",")
}

// linkWorkspace adds a symlinked fixture file, a symlink out of the root and a symlink that stays inside it.
func linkWorkspace(t *testing.T, root, outside string) {
	t.Helper()
	for link, target := range map[string]string{
		filepath.Join(root, fixturesDir, "y.json"): filepath.Join(outside, "z.json"),
		filepath.Join(root, "linked"):              outside,
		filepath.Join(root, "alias"):               filepath.Join(root, fixturesDir),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMockFixturesStaysInRoot(t *testing.T) {
	ctx := context.Background()
	root, outside := fixtureWorkspace(t)
	linkWorkspace(t, root, outside)
	for dir, want := range map[string]string{
		fixturesDir: "first,second", "./" + fixturesDir: "first,second",
		filepath.Join(root, fixturesDir): "first,second", "absent": "", "empty": "",
	} {
		fixtures, err := platform.LoadMockFixtures(ctx, root, dir, testFixtureLimits())
		if err != nil || responsesOf(fixtures) != want {
			t.Errorf("%s: got %q, %v; want %q", dir, responsesOf(fixtures), err, want)
		}
	}
	for name, dir := range map[string]string{
		"parent": "../outside", "inner parent": "fixtures/../../outside", "absolute outside": outside,
		"symlinked directory": "linked", "symlinked parent": "linked/sub", "symlink inside root": "alias",
		"empty name": "", "root": ".",
	} {
		fixtures, err := platform.LoadMockFixtures(ctx, root, dir, testFixtureLimits())
		if err == nil || strings.Contains(err.Error(), root) || strings.Contains(err.Error(), outside) {
			t.Errorf("%s: got %q, %v; want a refusal without a host path", name, responsesOf(fixtures), err)
		}
	}
}

func TestLoadMockFixturesBoundsTheDirectory(t *testing.T) {
	ctx := context.Background()
	root, _ := fixtureWorkspace(t)
	_, err := platform.LoadMockFixtures(ctx, root, fixturesDir, platform.MockFixtureLimits{
		MaxFiles: 2, MaxBytes: 1024, MaxTotalBytes: 1 << 20,
	})
	if !errors.Is(err, platform.ErrListTooLarge) {
		t.Errorf("too many files: got %v", err)
	}
	_, err = platform.LoadMockFixtures(ctx, root, fixturesDir, platform.MockFixtureLimits{
		MaxFiles: 8, MaxBytes: 16, MaxTotalBytes: 1 << 20,
	})
	var readErr *platform.FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != platform.FileReadTooLarge || readErr.Name != "fixtures/a.json" {
		t.Errorf("oversized file: got %v", err)
	}
	writeTree(t, root, map[string]string{"fixtures/c.json": `{"response":1}`})
	_, err = platform.LoadMockFixtures(ctx, root, fixturesDir, testFixtureLimits())
	refusal, ok := errors.AsType[*l0.MockRefusalError](err)
	if !ok || refusal.Reason != l0.MockReasonFixtureInvalid ||
		!strings.Contains(refusal.Message, `"fixtures/c.json"`) || strings.Contains(refusal.Message, root) {
		t.Errorf("invalid fixture: got %v", err)
	}
}

func TestLoadMockFixturesBoundsTheTotal(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "workspace")
	files := map[string]string{
		"fixtures/a.json": fixtureJSON("first"), "fixtures/b.json": fixtureJSON("second"),
		"fixtures/c.json": fixtureJSON("third"), "fixtures/notes.txt": strings.Repeat("x", 4096),
	}
	writeTree(t, root, files)
	total := 0
	for name, body := range files {
		if strings.HasSuffix(name, ".json") {
			total += len(body)
		}
	}
	limits := platform.MockFixtureLimits{MaxFiles: 8, MaxBytes: 1024, MaxTotalBytes: total}
	fixtures, err := platform.LoadMockFixtures(ctx, root, fixturesDir, limits)
	if err != nil || responsesOf(fixtures) != "first,second,third" {
		t.Fatalf("fixtures at the total limit: got %q, %v", responsesOf(fixtures), err)
	}
	writeTree(t, root, map[string]string{"fixtures/d.json": fixtureJSON("fourth")})
	fixtures, err = platform.LoadMockFixtures(ctx, root, fixturesDir, limits)
	if !errors.Is(err, platform.ErrMockFixturesTooLarge) || fixtures != nil || strings.Contains(err.Error(), root) {
		t.Fatalf("fixtures over the total limit: got %q, %v", responsesOf(fixtures), err)
	}
	for _, limit := range []int{0, -1} {
		limits.MaxTotalBytes = limit
		_, err = platform.LoadMockFixtures(ctx, root, fixturesDir, limits)
		if !errors.Is(err, platform.ErrInvalidMockFixtureLimits) {
			t.Errorf("total limit %d: got %v, want a refusal", limit, err)
		}
	}
	if got := platform.DefaultMockFixtureLimits().MaxTotalBytes; got != platform.DefaultMockFixtureMaxTotalBytes {
		t.Errorf("default total limit = %d, want %d", got, platform.DefaultMockFixtureMaxTotalBytes)
	}
}
