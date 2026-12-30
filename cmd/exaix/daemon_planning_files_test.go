//go:build linux

package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func TestPlanningFilesRetainVerifiedRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var startup l1.StartupConfig
	startup.Config.Paths.Workspace = "Workspace"
	startup.Config.Paths.Requests = "Requests"
	startup.Config.Paths.Plans = "Plans"
	startup.Config.Paths.Active = "Active"
	startup.Config.Paths.Archive = "Archive"
	files, err := openPlanningFiles(dir, startup)
	if err != nil {
		t.Fatal(err)
	}

	workspace := filepath.Join(dir, "Workspace")
	const name = "request-12345678.md"
	const body = "Review the docs."
	if writeErr := os.WriteFile(filepath.Join(workspace, "Requests", name), []byte(body), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	retained := filepath.Join(dir, "Retained")
	if renameErr := os.Rename(workspace, retained); renameErr != nil {
		t.Fatal(renameErr)
	}
	data, err := files.ReadRequestFile(t.Context(), name)
	if err != nil || string(data) != body {
		t.Fatalf("scoped read = %q, %v", data, err)
	}
	const view = "request-12345678_plan.md"
	if writeErr := files.WritePlanView(t.Context(), view, []byte(body)); writeErr != nil {
		t.Fatal(writeErr)
	}
	data, err = os.ReadFile(filepath.Join(retained, "Plans", view))
	if err != nil || string(data) != body {
		t.Fatalf("scoped view = %q, %v", data, err)
	}
}

// openDescriptorsBelow lists the open descriptors of this process that point below dir.
func openDescriptorsBelow(t *testing.T, dir string) []string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	const table = "/proc/self/fd"
	entries, err := os.ReadDir(table)
	if err != nil {
		t.Fatal(err)
	}
	var open []string
	for _, entry := range entries {
		// A descriptor that another test closed after the listing has no link to read.
		target, linkErr := os.Readlink(filepath.Join(table, entry.Name()))
		if linkErr == nil && (target == resolved || strings.HasPrefix(target, resolved+string(filepath.Separator))) {
			open = append(open, target)
		}
	}
	return open
}

func requireNoOpenDescriptors(t *testing.T, dir string) {
	t.Helper()
	if open := openDescriptorsBelow(t, dir); len(open) != 0 {
		t.Fatalf("descriptors left open: %q", open)
	}
}

func TestPlanningFilesCloseAllRoots(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files, err := openPlanningFiles(dir, planViewStartup())
	if err != nil {
		t.Fatal(err)
	}
	roots := []*os.Root{files.requestsRoot, files.plansRoot, files.activeRoot, files.archiveRoot}
	for index, root := range roots {
		if _, statErr := root.Stat("."); statErr != nil {
			t.Fatalf("root %d is not open: %v", index, statErr)
		}
	}
	files.Close()
	for index, root := range roots {
		if _, statErr := root.Stat("."); statErr == nil {
			t.Fatalf("root %d stayed open", index)
		}
	}
	requireNoOpenDescriptors(t, dir)
	files.Close()
	daemonRequestFiles{}.Close()
}

func TestPlanningFilesPartialOpenClosesOpenedRoots(t *testing.T) {
	t.Parallel()
	for _, blocked := range []string{"Plans", "Active", "Archive"} {
		t.Run(blocked, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			workspace := filepath.Join(dir, "Workspace")
			if err := os.MkdirAll(workspace, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workspace, blocked), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := openPlanningFiles(dir, planViewStartup()); err == nil {
				t.Fatal("open succeeded over a regular file")
			}
			requireNoOpenDescriptors(t, dir)
		})
	}
}

func TestPlanningFilesRefuseOverlappingRoots(t *testing.T) {
	t.Parallel()
	refusals := map[string]func(*l1.StartupConfig){
		"requests equals plans":  func(s *l1.StartupConfig) { s.Config.Paths.Plans = s.Config.Paths.Requests },
		"requests equals active": func(s *l1.StartupConfig) { s.Config.Paths.Active = s.Config.Paths.Requests },
		"requests equals archive": func(s *l1.StartupConfig) {
			s.Config.Paths.Archive = s.Config.Paths.Requests
		},
		"archive equals plans":  func(s *l1.StartupConfig) { s.Config.Paths.Archive = s.Config.Paths.Plans },
		"archive equals active": func(s *l1.StartupConfig) { s.Config.Paths.Archive = s.Config.Paths.Active },
		"requests contains plans": func(s *l1.StartupConfig) {
			s.Config.Paths.Plans = filepath.Join(s.Config.Paths.Requests, "Plans")
		},
		"requests contains archive": func(s *l1.StartupConfig) {
			s.Config.Paths.Archive = filepath.Join(s.Config.Paths.Requests, "Archive")
		},
		"plans contains active": func(s *l1.StartupConfig) {
			s.Config.Paths.Active = filepath.Join(s.Config.Paths.Plans, "Active")
		},
		"plans contains archive": func(s *l1.StartupConfig) {
			s.Config.Paths.Archive = filepath.Join(s.Config.Paths.Plans, "Archive")
		},
		"archive contains active": func(s *l1.StartupConfig) {
			s.Config.Paths.Active = filepath.Join(s.Config.Paths.Archive, "Active")
		},
		"cleaned requests equals plans": func(s *l1.StartupConfig) {
			s.Config.Paths.Plans = s.Config.Paths.Requests + "/."
		},
	}
	for name, configure := range refusals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			startup := planViewStartup()
			configure(&startup)
			files, err := openPlanningFiles(dir, startup)
			if !errors.Is(err, platform.ErrWatchPathUnsafe) {
				files.Close()
				t.Fatalf("open = %v, want ErrWatchPathUnsafe", err)
			}
			requireNoOpenDescriptors(t, dir)
		})
	}
	t.Run("plans equals active is allowed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		startup := planViewStartup()
		startup.Config.Paths.Active = startup.Config.Paths.Plans
		files, err := openPlanningFiles(dir, startup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(files.Close)
		plans, plansErr := files.plansRoot.Stat(".")
		active, activeErr := files.activeRoot.Stat(".")
		if plansErr != nil || activeErr != nil || !os.SameFile(plans, active) {
			t.Fatalf("shared roots = %v, %v, want one directory", plansErr, activeErr)
		}
	})
}

// planningSetup is one planning construction over a disposable workspace.
type planningSetup struct {
	root    string
	startup l1.StartupConfig
	journal *checkpointedJournal
	logger  *slog.Logger
	seams   *daemon.AttemptSeams
	owner   uint32
	config  func() daemon.PlanningConfigSnapshot
	portal  *daemonPortalAdapter
}

func newPlanningSetup(t *testing.T) *planningSetup {
	t.Helper()
	// The journal stays outside the workspace root, so its descriptors are not counted.
	store, err := journalstore.Open(filepath.Join(t.TempDir(), "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := &planningSetup{
		root: t.TempDir(), startup: planViewStartup(),
		journal: newCheckpointedJournal(store, nil), logger: slog.New(slog.DiscardHandler),
		portal: testPortalAdapter(t),
		seams: &daemon.AttemptSeams{
			Runtime: &daemonWorkerRuntime{}, Assets: daemonAttemptAssets{},
			Workspaces: daemonAttemptWorkspaces{}, Channels: daemonAttemptChannels{}, NewToken: newAttemptToken,
		},
	}
	for _, dir := range []string{attemptAgentsDir, attemptSkillsDir} {
		path := filepath.Join(workspacePath(s.root, s.startup.Config.Paths.Blueprints), dir)
		if err = os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.startup.Config.Planning.Image = "registry.example/worker@sha256:" + strings.Repeat("1", 64)
	return s
}

func (s *planningSetup) open() (daemonPlanning, error) {
	attempts := func(string, l1.StartupConfig, *slog.Logger) *daemon.AttemptSeams { return s.seams }
	return openDaemonPlanningWith(
		attempts, s.root, s.startup,
		l0.ProviderSelection{Provider: leaf.ProviderMock, Model: "mock", ID: "mock"},
		l0.ProviderRoutePlan{},
		s.config, s.journal, nil, nil, s.portal, s.owner, s.logger,
	)
}

func TestOpenDaemonPlanningReleasesFullWiringOnClose(t *testing.T) {
	t.Parallel()
	s := newPlanningSetup(t)
	planning, err := s.open()
	if err != nil || planning.controller == nil {
		t.Fatalf("open = %v, controller %v", err, planning.controller)
	}
	if len(openDescriptorsBelow(t, s.root)) == 0 {
		t.Fatal("the wiring holds no descriptor, so the release check is empty")
	}
	planning.close()
	requireNoOpenDescriptors(t, s.root)
	planning.close()
}

func TestOpenDaemonPlanningErrorClosesOpenedRoots(t *testing.T) {
	t.Parallel()
	replaceWithFile := func(t *testing.T, path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	blueprint := func(s *planningSetup, dir string) string {
		return filepath.Join(workspacePath(s.root, s.startup.Config.Paths.Blueprints), dir)
	}
	tests := map[string]func(*testing.T, *planningSetup){
		"run root": func(t *testing.T, s *planningSetup) {
			t.Helper()
			replaceWithFile(t, filepath.Join(s.root, s.startup.Config.Paths.Runtime, planningRunsResource))
		},
		"run root without planning": func(t *testing.T, s *planningSetup) {
			t.Helper()
			s.startup.Config.Planning.Image = ""
			replaceWithFile(t, filepath.Join(s.root, s.startup.Config.Paths.Runtime, planningRunsResource))
		},
		"memory store": func(t *testing.T, s *planningSetup) {
			t.Helper()
			replaceWithFile(t, filepath.Join(s.root, ".exa", "memory.db", "child"))
		},
		"coordinator": func(_ *testing.T, s *planningSetup) { s.seams.NewToken = nil },
		"agents source": func(t *testing.T, s *planningSetup) {
			t.Helper()
			replaceWithFile(t, blueprint(s, attemptAgentsDir))
		},
		"skills source": func(t *testing.T, s *planningSetup) {
			t.Helper()
			replaceWithFile(t, blueprint(s, attemptSkillsDir))
		},
		"controller": func(_ *testing.T, s *planningSetup) { s.logger = nil },
	}
	for name, breakSetup := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newPlanningSetup(t)
			breakSetup(t, s)
			planning, err := s.open()
			if err == nil {
				planning.close()
				t.Fatal("open succeeded")
			}
			planning.close()
			requireNoOpenDescriptors(t, s.root)
		})
	}
}

func TestOpenDaemonPlanningZeroResourceStartupKeepsClose(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*planningSetup){
		"no image":   func(s *planningSetup) { s.startup.Config.Planning.Image = "" },
		"no backend": func(s *planningSetup) { s.seams = nil },
	}
	for name, disable := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newPlanningSetup(t)
			disable(s)
			planning, err := s.open()
			if err != nil || planning.controller != nil || planning.runs == nil {
				t.Fatalf("open = %v, controller %v", err, planning.controller)
			}
			requireOpenViewRoots(t, planning.requests)
			requireRunRootUntilClose(t, s.root, planning)
		})
	}
}

func requireOpenViewRoots(t *testing.T, files daemonRequestFiles) {
	t.Helper()
	for _, root := range []*os.Root{files.requestsRoot, files.plansRoot, files.activeRoot, files.archiveRoot} {
		if _, err := root.Stat("."); err != nil {
			t.Fatalf("a view root is not open: %v", err)
		}
	}
}

// requireRunRootUntilClose uses the run root, closes the planning twice and expects every handle released.
func requireRunRootUntilClose(t *testing.T, dir string, planning daemonPlanning) {
	t.Helper()
	runs, slot := planningRunSlot(t, planning)
	if _, err := runs.PublishRunContent(t.Context(), slot, []byte("plan")); err != nil {
		t.Fatalf("publish through the open run root: %v", err)
	}
	planning.close()
	requireNoOpenDescriptors(t, dir)
	if _, err := runs.ReadRunContent(t.Context(), slot); err == nil {
		t.Fatal("the run root stayed open")
	}
	planning.close()
}

func planningRunSlot(t *testing.T, planning daemonPlanning) (*l1.RunDirectory, l1.RunSlot) {
	t.Helper()
	runs, err := planning.runs(leaf.RunID("11111111-1111-4111-8111-111111111111"))
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, daemon.PlanSlotItem)
	if err != nil {
		t.Fatal(err)
	}
	return runs, slot
}
