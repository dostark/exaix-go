package platform

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

type knowledgeLangCase struct {
	name      string
	file      string
	content   string
	wantLang  string
	wantTest  string
	wantBuild string
}

func TestRefreshKnowledgeCardDetectsLanguages(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	tests := []knowledgeLangCase{
		{
			name:      "go",
			file:      "go.mod",
			content:   "module example.com/svc\n\ngo 1.24\n",
			wantLang:  "go",
			wantTest:  "go test ./...",
			wantBuild: "go build ./...",
		},
		{
			name:      "node",
			file:      "package.json",
			content:   `{"name":"web","scripts":{"build":"tsc","test":"vitest","lint":"eslint ."}}`,
			wantLang:  "node",
			wantTest:  "npm test",
			wantBuild: "npm run build",
		},
		{
			name:     "python",
			file:     "pyproject.toml",
			content:  "[project]\nname = \"pyapp\"\n",
			wantLang: "python",
			wantTest: "pytest",
		},
		{
			name:      "rust",
			file:      "Cargo.toml",
			content:   "[package]\nname = \"rsapp\"\n",
			wantLang:  "rust",
			wantTest:  "cargo test",
			wantBuild: "cargo build",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runKnowledgeLangCase(t, tc, now)
		})
	}
}

func runKnowledgeLangCase(t *testing.T, tc knowledgeLangCase, now time.Time) {
	t.Helper()
	portalDir := t.TempDir()
	workspace := t.TempDir()
	portalsMeta := filepath.Join(workspace, "Portals")
	if err := os.WriteFile(filepath.Join(portalDir, tc.file), []byte(tc.content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(portalDir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	res, err := RefreshKnowledgeCard("repo", portalDir, workspace, "Portals", now, logger)
	if err != nil {
		t.Fatalf("RefreshKnowledgeCard: %v", err)
	}
	if !res.Refreshed || !slices.Equal(res.Card.Languages, []string{tc.wantLang}) {
		t.Fatalf("unexpected result: refreshed=%v langs=%v", res.Refreshed, res.Card.Languages)
	}
	if res.Card.Commands.Test != tc.wantTest || res.Card.Commands.Build != tc.wantBuild {
		t.Fatalf("Commands = %+v, want build=%q test=%q", res.Card.Commands, tc.wantBuild, tc.wantTest)
	}
	assertKnowledgeCardOnDisk(t, portalDir, portalsMeta, res.Card.ConfigFilesHash)
	assertKnowledgeRefreshLog(t, logBuf.Bytes(), "repo", res.Card.ConfigFilesHash)
}

func assertKnowledgeCardOnDisk(t *testing.T, portalDir, portalsMeta, wantHash string) {
	t.Helper()
	outPath := filepath.Join(portalsMeta, "repo", schemas.KnowledgeCardFileName)
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read knowledge.json: %v", err)
	}
	var decoded schemas.KnowledgeCard
	if unmarshalErr := json.Unmarshal(raw, &decoded); unmarshalErr != nil {
		t.Fatalf("unmarshal knowledge.json: %v", unmarshalErr)
	}
	if decoded.ConfigFilesHash != wantHash {
		t.Fatalf("disk hash = %q, want %q", decoded.ConfigFilesHash, wantHash)
	}
	portalCard := filepath.Join(portalDir, schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(portalCard); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("portal target must not receive knowledge.json, stat err = %v", statErr)
	}
}

func assertKnowledgeRefreshLog(t *testing.T, raw []byte, wantPortal, wantHash string) {
	t.Helper()
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("decode slog JSON %q: %v", string(raw), err)
	}
	if rec["msg"] != EventKnowledgeCardRefreshed ||
		rec["portal"] != wantPortal ||
		rec["config_files_hash"] != wantHash {
		t.Fatalf("slog record = %v, want msg=%q portal=%q hash=%q",
			rec, EventKnowledgeCardRefreshed, wantPortal, wantHash)
	}
}

func TestRefreshKnowledgeCardCacheHitAndInvalidation(t *testing.T) {
	portalDir := t.TempDir()
	workspace := t.TempDir()
	goModPath := filepath.Join(portalDir, "go.mod")
	if err := os.WriteFile(goModPath, []byte("module example.com/v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)

	first, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", t1, nil)
	if err != nil || !first.Refreshed {
		t.Fatalf("first RefreshKnowledgeCard = %+v, %v; want Refreshed=true", first, err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	second, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", t2, logger)
	if err != nil {
		t.Fatalf("second RefreshKnowledgeCard: %v", err)
	}
	if second.Refreshed || second.Card.GeneratedAt != first.Card.GeneratedAt {
		t.Fatalf("cache hit unexpected refresh=%v generated_at=%q", second.Refreshed, second.Card.GeneratedAt)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("cache hit emitted unexpected log: %s", logBuf.String())
	}

	if writeErr := os.WriteFile(goModPath, []byte("module example.com/v2\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	third, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", t3, logger)
	if err != nil {
		t.Fatalf("third RefreshKnowledgeCard: %v", err)
	}
	if !third.Refreshed || third.Card.ConfigFilesHash == first.Card.ConfigFilesHash {
		t.Fatalf("expected refresh with new hash, got refreshed=%v hash=%q",
			third.Refreshed, third.Card.ConfigFilesHash)
	}
	if !strings.Contains(logBuf.String(), EventKnowledgeCardRefreshed) {
		t.Fatalf("invalidation did not emit %q: %s", EventKnowledgeCardRefreshed, logBuf.String())
	}
}

func TestRefreshKnowledgeCardRefusesSymlinkEscapeAndBadInputs(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	t.Run("config symlink outside portal root refused", func(t *testing.T) {
		checkSymlinkEscapeRefused(t, now)
	})
	t.Run("invalid portal alias rejected", func(t *testing.T) {
		checkInvalidPortalAliases(t, now)
	})
	t.Run("oversized config file rejected", func(t *testing.T) {
		checkOversizedConfigFile(t, now)
	})
}

func checkSymlinkEscapeRefused(t *testing.T, now time.Time) {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	portalDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(portalDir, "go.mod")); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	portalsMeta := filepath.Join(workspace, "Portals")
	_, err := RefreshKnowledgeCard("escape", portalDir, workspace, "Portals", now, nil)
	var readErr *FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != FileReadSymlink {
		t.Fatalf("RefreshKnowledgeCard(symlink go.mod) = %v, want FileReadSymlink", err)
	}
	outPath := filepath.Join(portalsMeta, "escape", schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("knowledge.json should not exist after symlink refusal, stat err = %v", statErr)
	}
}

func checkInvalidPortalAliases(t *testing.T, now time.Time) {
	t.Helper()
	portalDir := t.TempDir()
	workspace := t.TempDir()
	for _, alias := range []string{"", ".", "..", "../escape", "a/b", `a\b`} {
		_, err := RefreshKnowledgeCard(alias, portalDir, workspace, "Portals", now, nil)
		var readErr *FileReadError
		if !errors.As(err, &readErr) || readErr.Kind != FileReadInvalidName {
			t.Fatalf("alias %q: err = %v, want FileReadInvalidName", alias, err)
		}
	}
}

func checkOversizedConfigFile(t *testing.T, now time.Time) {
	t.Helper()
	portalDir := t.TempDir()
	workspace := t.TempDir()
	oversized := bytes.Repeat([]byte("a"), maxKnowledgeConfigFileBytes+1)
	if err := os.WriteFile(filepath.Join(portalDir, "go.mod"), oversized, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := RefreshKnowledgeCard("big", portalDir, workspace, "Portals", now, nil)
	var readErr *FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != FileReadTooLarge {
		t.Fatalf("oversized go.mod err = %v, want FileReadTooLarge", err)
	}
}

func TestRefreshKnowledgeCardKeepsReadOnlyPortalUntouched(t *testing.T) {
	portalDir := t.TempDir()
	goModPath := filepath.Join(portalDir, "go.mod")
	if err := os.WriteFile(goModPath, []byte("module example.com/ro\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(portalDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(portalDir, 0o700)
		_ = os.Chmod(goModPath, 0o600)
	})

	workspace := t.TempDir()
	portalsMeta := filepath.Join(workspace, "Portals")
	res, err := RefreshKnowledgeCard("ro-portal", portalDir, workspace, "Portals", time.Now(), nil)
	if err != nil {
		t.Fatalf("RefreshKnowledgeCard on read-only portal: %v", err)
	}
	if !res.Refreshed || !slices.Equal(res.Card.Languages, []string{"go"}) {
		t.Fatalf("unexpected result: %+v", res)
	}
	outPath := filepath.Join(portalsMeta, "ro-portal", schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(outPath); statErr != nil {
		t.Fatalf("expected workspace knowledge.json: %v", statErr)
	}
}

func TestFixKnowledgeCardEmptyPortalDir(t *testing.T) {
	portalDir := t.TempDir()
	workspace := t.TempDir()
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)

	res, err := RefreshKnowledgeCard("empty-repo", portalDir, workspace, "Portals", now, nil)
	if err != nil {
		t.Fatalf("RefreshKnowledgeCard(empty dir) = %v, want nil", err)
	}
	if !res.Refreshed {
		t.Fatalf("expected Refreshed=true for empty portal dir")
	}
	if len(res.Card.Languages) != 0 || len(res.Card.TopLevelDirs) != 0 {
		t.Fatalf("unexpected languages=%v dirs=%v, want empty", res.Card.Languages, res.Card.TopLevelDirs)
	}
	outPath := filepath.Join(workspace, "Portals", "empty-repo", schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(outPath); statErr != nil {
		t.Fatalf("expected knowledge.json for empty portal dir: %v", statErr)
	}
}

func TestFixKnowledgeCardCacheMissOnPortalAliasMismatch(t *testing.T) {
	portalDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(portalDir, "go.mod"), []byte("module example.com/m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)

	first, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", now, nil)
	if err != nil || !first.Refreshed {
		t.Fatalf("first RefreshKnowledgeCard = %+v, %v", first, err)
	}
	// Overwrite cached knowledge.json with matching hash/version but wrong portal alias.
	tampered := first.Card
	tampered.Portal = "other-portal"
	raw, err := json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(workspace, "Portals", "svc", schemas.KnowledgeCardFileName)
	if writeErr := os.WriteFile(outPath, raw, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}

	second, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", now.Add(time.Minute), nil)
	if err != nil {
		t.Fatalf("second RefreshKnowledgeCard = %v", err)
	}
	if !second.Refreshed || second.Card.Portal != "svc" {
		t.Fatalf("expected cache miss and rewrite for portal alias mismatch, got refreshed=%v portal=%q",
			second.Refreshed, second.Card.Portal)
	}
}

func TestFixKnowledgeCardSkipsControlCharDirsAndRejectsControlAlias(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	portalDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(portalDir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, badDir := range []string{"bad\ndir", "bad\rdir", "\x1b[31mred"} {
		if err := os.Mkdir(filepath.Join(portalDir, badDir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	workspace := t.TempDir()

	res, err := RefreshKnowledgeCard("clean", portalDir, workspace, "Portals", now, nil)
	if err != nil {
		t.Fatalf("RefreshKnowledgeCard: %v", err)
	}
	if !slices.Equal(res.Card.TopLevelDirs, []string{"src"}) {
		t.Fatalf("TopLevelDirs = %q, want [src]", res.Card.TopLevelDirs)
	}

	for _, badAlias := range []string{"bad\nalias", "bad\ralias", "\x1b[31mred", "tab\talias"} {
		_, aliasErr := RefreshKnowledgeCard(badAlias, portalDir, workspace, "Portals", now, nil)
		var readErr *FileReadError
		if !errors.As(aliasErr, &readErr) || readErr.Kind != FileReadInvalidName {
			t.Fatalf("alias %q: err = %v, want FileReadInvalidName", badAlias, aliasErr)
		}
	}
}

func TestFixKnowledgeCardRefusesNonRegularConfigFile(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	portalDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(portalDir, "go.mod"), 0o700); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()

	_, err := RefreshKnowledgeCard("dir-config", portalDir, workspace, "Portals", now, nil)
	var readErr *FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != FileReadNotRegular {
		t.Fatalf("RefreshKnowledgeCard(dir go.mod) = %v, want FileReadNotRegular", err)
	}
}

func TestFixKnowledgeCardRefusesMetadataSymlink(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	portalDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(portalDir, "go.mod"), []byte("module example.com/s\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("symlinked Portals directory", func(t *testing.T) {
		checkSymlinkedPortalsDir(t, portalDir, now)
	})
	t.Run("symlinked Portals alias directory", func(t *testing.T) {
		checkSymlinkedPortalAliasDir(t, portalDir, now)
	})
	t.Run("workspace-escaping paths.portals", func(t *testing.T) {
		checkWorkspaceEscapingPortalsPath(t, portalDir, now)
	})
}

func checkSymlinkedPortalsDir(t *testing.T, portalDir string, now time.Time) {
	t.Helper()
	workspace := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(workspace, "Portals")); err != nil {
		t.Fatal(err)
	}
	_, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", now, nil)
	var readErr *FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != FileReadSymlink {
		t.Fatalf("RefreshKnowledgeCard(symlink Portals) = %v, want FileReadSymlink", err)
	}
	escapedPath := filepath.Join(outside, "svc", schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(escapedPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("wrote knowledge.json outside workspace through symlinked Portals: statErr=%v", statErr)
	}
}

func checkSymlinkedPortalAliasDir(t *testing.T, portalDir string, now time.Time) {
	t.Helper()
	workspace := t.TempDir()
	outside := t.TempDir()
	portalsDir := filepath.Join(workspace, "Portals")
	if err := os.MkdirAll(portalsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(portalsDir, "svc")); err != nil {
		t.Fatal(err)
	}
	_, err := RefreshKnowledgeCard("svc", portalDir, workspace, "Portals", now, nil)
	var readErr *FileReadError
	if !errors.As(err, &readErr) || readErr.Kind != FileReadSymlink {
		t.Fatalf("RefreshKnowledgeCard(symlink alias dir) = %v, want FileReadSymlink", err)
	}
	escapedPath := filepath.Join(outside, schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(escapedPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("wrote knowledge.json outside workspace through symlinked alias dir: statErr=%v", statErr)
	}
}

func checkWorkspaceEscapingPortalsPath(t *testing.T, portalDir string, now time.Time) {
	t.Helper()
	parent := t.TempDir()
	workspace := filepath.Join(parent, "ws")
	outside := filepath.Join(parent, "outside")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, badRel := range []string{"../outside", outside, "/tmp/outside", "", ".", ".."} {
		_, err := RefreshKnowledgeCard("svc", portalDir, workspace, badRel, now, nil)
		var readErr *FileReadError
		if !errors.As(err, &readErr) || readErr.Kind != FileReadInvalidName {
			t.Fatalf("portalsRelPath %q: err = %v, want FileReadInvalidName", badRel, err)
		}
	}
	escapedPath := filepath.Join(outside, "svc", schemas.KnowledgeCardFileName)
	if _, statErr := os.Stat(escapedPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("wrote knowledge.json outside workspace: statErr=%v", statErr)
	}
}
