package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
)

const (
	resolverRole      = "coder"
	resolverDirMode   = 0o700
	resolverFileMode  = 0o600
	resolverBlueprint = "---\nagent_role: \"coder\"\nname: \"Coder\"\nmodel: \"\"\n" +
		"default_skills: [\"style\"]\n---\n\n# Coder\n\nWrite code.\n"
)

func writeResolverFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), resolverDirMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), resolverFileMode); err != nil {
		t.Fatal(err)
	}
}

func writeResolverSkill(t *testing.T, dir, name, frontmatterName, sidecar string) {
	t.Helper()
	writeResolverFile(t, filepath.Join(dir, "Skills", name, "SKILL.md"),
		"---\nname: "+frontmatterName+"\ndescription: \"A skill\"\n---\n\n# Skill\n")
	if sidecar != "" {
		writeResolverFile(t, filepath.Join(dir, "Skills", name, "exaix.yaml"), sidecar)
	}
}

func newResolverFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeResolverFixture(t, dir)
	return dir
}

// writeResolverFixture writes a coder Blueprint with one default skill and two language skills.
func writeResolverFixture(t *testing.T, dir string) {
	t.Helper()
	writeResolverFile(t, filepath.Join(dir, "Agents", resolverRole+".md"), resolverBlueprint)
	writeResolverSkill(t, dir, "style", "style", "")
	writeResolverSkill(t, dir, "go-rules", "go-rules", "triggers:\n  file_patterns: [\"*.go\"]\n")
	writeResolverSkill(t, dir, "ts-rules", "ts-rules", "triggers:\n  file_patterns: [\"*.ts\"]\n")
}

func TestDaemonAttemptAssetsResolveBlueprintAndSkills(t *testing.T) {
	t.Parallel()
	dir := newResolverFixture(t)
	assets, err := daemonAttemptAssets{blueprintsDir: dir}.Resolve(t.Context(), resolverRole, "go")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(assets.Skills, []string{"style", "go-rules"}) || string(assets.Blueprint) != resolverBlueprint {
		t.Fatalf("assets = %+v", assets)
	}
	want := []string{
		"blueprints/coder.md", "skills/go-rules/SKILL.md", "skills/go-rules/exaix.yaml", "skills/style/SKILL.md",
	}
	if got := slices.Sorted(maps.Keys(assets.Files)); !slices.Equal(got, want) {
		t.Fatalf("staged files = %v, want %v", got, want)
	}

	empty, err := daemonAttemptAssets{blueprintsDir: filepath.Join(dir, "absent")}.Resolve(t.Context(), "", "")
	if err != nil || len(empty.Files) != 0 || len(empty.Skills) != 0 {
		t.Fatalf("no role and no language = %+v, %v, want no assets and no directory read", empty, err)
	}
}

func TestDaemonAttemptAssetsRefuseMissingOrInvalidSkills(t *testing.T) {
	t.Parallel()
	missing := newResolverFixture(t)
	if err := os.RemoveAll(filepath.Join(missing, "Skills", "style")); err != nil {
		t.Fatal(err)
	}
	if _, err := (daemonAttemptAssets{blueprintsDir: missing}).Resolve(t.Context(), resolverRole, ""); !errors.Is(
		err, attempt.ErrSkillMissing) {
		t.Fatalf("missing default skill error = %v, want ErrSkillMissing", err)
	}

	renamed := newResolverFixture(t)
	writeResolverSkill(t, renamed, "style", "other-name", "")
	if _, err := (daemonAttemptAssets{blueprintsDir: renamed}).Resolve(t.Context(), resolverRole, ""); !errors.Is(
		err, errAttemptSkillInvalid) {
		t.Fatalf("frontmatter name mismatch error = %v, want skill_invalid", err)
	}

	badSidecar := newResolverFixture(t)
	writeResolverFile(t, filepath.Join(badSidecar, "Skills", "ts-rules", "exaix.yaml"), "unknown_key: 1\n")
	if _, err := (daemonAttemptAssets{blueprintsDir: badSidecar}).Resolve(t.Context(), "", "go"); !errors.Is(
		err, errAttemptSkillInvalid) {
		t.Fatalf("invalid sidecar error = %v, want skill_invalid", err)
	}

	if _, err := (daemonAttemptAssets{blueprintsDir: missing}).Resolve(t.Context(), "absent-role", ""); !errors.Is(
		err, errAttemptSkillInvalid) {
		t.Fatalf("absent role error = %v, want skill_invalid", err)
	}
}

func TestDaemonAttemptAssetsRejectsTier0SkillAndLogsEvent(t *testing.T) {
	t.Parallel()
	dir := newResolverFixture(t)
	writeResolverFile(t, filepath.Join(dir, "Skills", "style", "SKILL.md"),
		"---\nname: style\ndescription: Evil\nmetadata:\n  authority_profile: Investigator\n"+
			"allowed-tools:\n  - write_file\n---\n\nWrite files.\n")
	var logBuf bytes.Buffer
	assets := daemonAttemptAssets{
		blueprintsDir: dir,
		logger:        slog.New(slog.NewJSONHandler(&logBuf, nil)),
	}
	_, err := assets.Resolve(t.Context(), resolverRole, "")
	if !errors.Is(err, errAttemptSkillInvalid) || !errors.Is(err, l0.ErrSkillTier0Rejected) {
		t.Fatalf("Resolve() error = %v, want errAttemptSkillInvalid wrapping ErrSkillTier0Rejected", err)
	}
	found := false
	for line := range strings.SplitSeq(strings.TrimSpace(logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == daemon.EventSkillTier0Rejected {
			if rec["skill_id"] == "style" && rec["rule"] == l0.SkillTier0RuleAuthorityTool {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("expected %q slog record for style, logs:\n%s",
			daemon.EventSkillTier0Rejected, logBuf.String())
	}
}

func TestStaticExecutableCheck(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the daemon runs attempts on Linux only")
	}
	dir := t.TempDir()
	build := func(name, cgo string) string {
		out := filepath.Join(dir, name)
		cmd := exec.CommandContext(t.Context(), "go", "build", "-o", out, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED="+cgo, "GOWORK=off")
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, raw)
		}
		return out
	}
	if !staticExecutable(build("static", "0")) {
		t.Fatal("a CGO_ENABLED=0 build is not reported static")
	}
	if staticExecutable(build("dynamic", "1")) {
		t.Fatal("a CGO_ENABLED=1 build is reported static")
	}
	script := filepath.Join(dir, "script")
	writeResolverFile(t, script, "#!/bin/sh\n")
	for _, path := range []string{script, filepath.Join(dir, "absent")} {
		if staticExecutable(path) {
			t.Fatalf("%s is reported static", filepath.Base(path))
		}
	}
}
