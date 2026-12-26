package l0

import (
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

func testScopeStep(t *testing.T, actions ...schemas.PlanAction) schemas.PlanStep {
	t.Helper()
	return schemas.PlanStep{Step: 1, Title: "t", Description: "d", Actions: schemas.Set(actions)}
}

func testPathAction(tool, path string) schemas.PlanAction {
	return schemas.PlanAction{
		Tool: tool,
		Params: map[string]schemas.Value{
			"path": {Kind: schemas.KindString, Text: path},
		},
	}
}

func TestCheckStepScopeAllowsNewFilesInActionDirs(t *testing.T) {
	t.Parallel()
	step := testScopeStep(
		t,
		testPathAction("write_file", "src/app.go"),
		testPathAction("delete_file", "src/remove.go"),
	)
	scope, err := StepScopeOf(step)
	if err != nil {
		t.Fatalf("StepScopeOf: %v", err)
	}
	if !slices.Equal(scope.Paths, []string{"src/app.go", "src/remove.go"}) ||
		!slices.Equal(scope.Dirs, []string{"src"}) {
		t.Fatalf("scope = %+v", scope)
	}
	changes := []TreeChange{
		{Path: "src/other.go", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "src/new.go", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "src/app.go", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "root.go", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "src/nested/new.go", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "src/remove.go", Op: TreeChangeDelete, OldMode: 0o100644},
	}
	decision := CheckStepScope(scope, changes)
	wantOutside := []TreeChange{
		{Path: "root.go", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "src/other.go", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
	}
	if !slices.Equal(decision.Outside, wantOutside) {
		t.Errorf("Outside = %+v, want %+v", decision.Outside, wantOutside)
	}
	rootStep := testScopeStep(t, testPathAction("write_file", "main.go"))
	rootScope, err := StepScopeOf(rootStep)
	if err != nil {
		t.Fatalf("root StepScopeOf: %v", err)
	}
	if len(rootScope.Dirs) != 0 {
		t.Fatalf("root action widened directories: %+v", rootScope)
	}
	rootDecision := CheckStepScope(rootScope, []TreeChange{
		{Path: "main.go", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "root.go", Op: TreeChangeCreate, Mode: 0o100644},
	})
	if !slices.Equal(rootDecision.Outside, []TreeChange{{Path: "root.go", Op: TreeChangeCreate, Mode: 0o100644}}) {
		t.Errorf("root Outside = %+v", rootDecision.Outside)
	}
	emptyScope, err := StepScopeOf(testScopeStep(t, schemas.PlanAction{Tool: "list_directory"}))
	if err != nil {
		t.Fatalf("no-path StepScopeOf: %v", err)
	}
	emptyDecision := CheckStepScope(emptyScope, []TreeChange{{
		Path: "any.txt", Op: TreeChangeCreate, Mode: 0o100644,
	}})
	if len(emptyDecision.Outside) != 1 {
		t.Errorf("no-action scope allowed a change: %+v", emptyDecision)
	}
}

func TestSensitivePathNeedsExactAction(t *testing.T) {
	t.Parallel()
	step := testScopeStep(
		t,
		testPathAction("write_file", ".github/workflows/ci.yml"),
		testPathAction("write_file", ".gitignore"),
	)
	scope, err := StepScopeOf(step)
	if err != nil {
		t.Fatalf("StepScopeOf: %v", err)
	}
	decision := CheckStepScope(scope, []TreeChange{
		{Path: "docs/.gitignore", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: ".github/workflows/ci.yml", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: ".github/workflows/evil.yml", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: ".gitignore", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: ".gitlab-ci.yml", Op: TreeChangeCreate, Mode: 0o100644},
	})
	wantSensitive := []TreeChange{
		{Path: ".github/workflows/ci.yml", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: ".gitignore", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
	}
	if !slices.Equal(decision.Sensitive, wantSensitive) {
		t.Errorf("Sensitive = %+v, want %+v", decision.Sensitive, wantSensitive)
	}
	wantOutside := []TreeChange{
		{Path: ".github/workflows/evil.yml", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: ".gitlab-ci.yml", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "docs/.gitignore", Op: TreeChangeCreate, Mode: 0o100644},
	}
	if !slices.Equal(decision.Outside, wantOutside) {
		t.Errorf("Outside = %+v, want %+v", decision.Outside, wantOutside)
	}
	paths := []string{
		".github/workflows/ci.yml", ".gitlab-ci.yml", ".gitattributes", ".gitignore", ".gitmodules",
		".vscode/settings.json", ".idea/workspace.xml", ".devcontainer/devcontainer.json",
		".cursor/rules", ".claude/settings.json", ".codex/config.toml", ".agents/skills/a.md",
		".mcp.json", "app.code-workspace", ".husky/pre-commit", ".pre-commit-config.yaml",
		".bashrc", ".zshrc", "Makefile", "package.json", "AGENTS.md", "CLAUDE.md",
		"nested/.vscode/settings.json", "nested/Makefile",
	}
	for _, path := range paths {
		if !IsExecutionBearingPath(path) {
			t.Errorf("IsExecutionBearingPath(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"src/main.go", ".github/other.yml", "README.md", "docs/guide.md"} {
		if IsExecutionBearingPath(path) {
			t.Errorf("IsExecutionBearingPath(%q) = true, want false", path)
		}
	}
}

func TestScopeDecisionReportsFlagClasses(t *testing.T) {
	t.Parallel()
	step := testScopeStep(
		t,
		testPathAction("write_file", "go.sum"),
		testPathAction("write_file", "package-lock.json"),
		testPathAction("write_file", "bin/link"),
		testPathAction("write_file", "scripts/run.sh"),
		testPathAction("write_file", "src/main.go"),
	)
	scope, err := StepScopeOf(step)
	if err != nil {
		t.Fatalf("StepScopeOf: %v", err)
	}
	changes := []TreeChange{
		{Path: "scripts/run.sh", Op: TreeChangeModify, Mode: 0o100755, OldMode: 0o100644},
		{Path: "package-lock.json", Op: TreeChangeCreate, Mode: 0o100644},
		{Path: "go.sum", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "bin/link", Op: TreeChangeCreate, Mode: 0o120000},
		{Path: "src/main.go", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
	}
	decision := CheckStepScope(scope, changes)
	if len(decision.Outside) != 0 {
		t.Fatalf("flagged changes entered Outside: %+v", decision.Outside)
	}
	if !slices.Equal(decision.Lockfiles, []TreeChange{
		{Path: "go.sum", Op: TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "package-lock.json", Op: TreeChangeCreate, Mode: 0o100644},
	}) {
		t.Errorf("Lockfiles = %+v", decision.Lockfiles)
	}
	if !slices.Equal(decision.NewSymlinks, []TreeChange{
		{Path: "bin/link", Op: TreeChangeCreate, Mode: 0o120000},
	}) {
		t.Errorf("NewSymlinks = %+v", decision.NewSymlinks)
	}
	if !slices.Equal(decision.ExecutableChanges, []TreeChange{
		{Path: "scripts/run.sh", Op: TreeChangeModify, Mode: 0o100755, OldMode: 0o100644},
	}) {
		t.Errorf("ExecutableChanges = %+v", decision.ExecutableChanges)
	}
}

func testParamAction(tool string, params map[string]string) schemas.PlanAction {
	values := make(map[string]schemas.Value, len(params))
	for key, value := range params {
		values[key] = schemas.Value{Kind: schemas.KindString, Text: value}
	}
	return schemas.PlanAction{Tool: tool, Params: values}
}

// testToolAction returns an action whose paths satisfy each write tool.
func testToolAction(tool string) schemas.PlanAction {
	return testParamAction(tool, map[string]string{"path": "a.go", "from": "a.go", "to": "b.go"})
}

func TestStepScopeOfCanonicalizesAndRejectsDeferredTools(t *testing.T) {
	t.Parallel()
	step := testScopeStep(t, testParamAction("write", map[string]string{"file_path": "src/write.go"}))
	scope, err := StepScopeOf(step)
	if err != nil || !slices.Equal(scope.Paths, []string{"src/write.go"}) ||
		!slices.Equal(scope.Dirs, []string{"src"}) {
		t.Fatalf("aliased scope = %+v, %v", scope, err)
	}
	for _, tool := range []string{"run_command", "fetch_url", "unknown_tool"} {
		_, err := StepScopeOf(testScopeStep(t, testPathAction(tool, "src/a.go")))
		var approvalErr *PlanApprovalError
		if !errors.As(err, &approvalErr) || approvalErr.Reason != PlanApprovalReasonUnsupportedExecutionTool {
			t.Errorf("tool %q error = %v, want unsupported_execution_tool", tool, err)
		}
	}
	for _, path := range []string{"/etc/passwd", "../outside", `a\b`, "", "."} {
		for _, action := range []schemas.PlanAction{
			testPathAction("write_file", path),
			testParamAction("move_file", map[string]string{"from": path, "to": "b.go"}),
			testParamAction("move_file", map[string]string{"from": "a.go", "to": path}),
			testParamAction("copy_file", map[string]string{"source": "a.go", "destination": path}),
			testParamAction("copy_file", map[string]string{"source": path, "destination": "b.go"}),
		} {
			if _, err := StepScopeOf(testScopeStep(t, action)); err == nil {
				t.Errorf("%s accepted path %q", action.Tool, path)
			}
		}
	}
	for _, action := range []schemas.PlanAction{
		{Tool: "write_file"},
		testParamAction("write_file", map[string]string{"file_path": "a.go", "directory": "b"}),
		testParamAction("move_file", map[string]string{"from": "a.go"}),
	} {
		if _, err := StepScopeOf(testScopeStep(t, action)); err == nil {
			t.Errorf("%s accepted params %v", action.Tool, action.Params)
		}
	}
}

func TestStepScopeOfWriteToolsOnly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		steps []schemas.PlanAction
		paths []string
		dirs  []string
	}{
		{name: "read actions", steps: []schemas.PlanAction{
			testParamAction("search_text", map[string]string{"pattern": "x", "path": "."}),
			testPathAction("list_directory", "."),
			testParamAction("search_files", map[string]string{"pattern": "*.go"}),
			testPathAction("read_file", "src/app/a.go"),
		}},
		{name: "patch keeps the directory rule", steps: []schemas.PlanAction{
			testParamAction("edit", map[string]string{
				"path": "src/app/a.go", "old_string": "a", "new_string": "b",
			}),
		}, paths: []string{"src/app/a.go"}, dirs: []string{"src/app"}},
		{name: "move is exact", steps: []schemas.PlanAction{
			testParamAction("mv", map[string]string{"source": "src/old.go", "destination": "lib/new.go"}),
		}, paths: []string{"lib/new.go", "src/old.go"}},
		{name: "copy is exact", steps: []schemas.PlanAction{
			testParamAction("copy_file", map[string]string{"from": "src/old.go", "to": "lib/new.go"}),
		}, paths: []string{"lib/new.go"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scope, err := StepScopeOf(testScopeStep(t, tt.steps...))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(scope.Paths, tt.paths) || !slices.Equal(scope.Dirs, tt.dirs) {
				t.Fatalf("scope = %+v, want paths %v and dirs %v", scope, tt.paths, tt.dirs)
			}
		})
	}
}
