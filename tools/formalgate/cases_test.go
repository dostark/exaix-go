package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Fixture names.
const (
	casesDir      = "testdata/cases"
	baseDir       = "testdata/base/runlifecycle/dafny"
	componentName = "runlifecycle"
	caseFile      = "case.json"
	approvedFile  = "approved.json"
	auditFile     = "audit.txt"
	verifyFile    = "verify.csv"
	factsFile     = "facts.json"
	treeDir       = "tree"
	lockFile      = "lock.json"
	baseFacts     = "testdata/base/facts.json"
	noFacts       = "null"
	fixtureModule = "example.com/formal/internal/verified/runlifecycle"
	csvHeader     = "TestResult.DisplayName,TestResult.Outcome"
	envDafny      = "EXAIX_GO_DAFNY"
	envPlugin     = "EXAIX_GO_FORMALGATE_PLUGIN"
	envUpdate     = "EXAIX_GO_FORMALGATE_UPDATE"
)

// Fixture limits.
const (
	liveSlots = 4
	filePerm  = 0o644
	dirPerm   = 0o755
)

// fixtureCase is the case.json of one escape fixture.
type fixtureCase struct {
	Description string       `json:"description"`
	Want        []checkID    `json:"want"`
	Symlink     *symlinkSpec `json:"symlink,omitempty"`
}

// symlinkSpec is a symlink that the test makes in the dafny folder.
type symlinkSpec struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// liveOnly are the rules that need the Dafny binary and have no recording.
func liveOnly() []checkID {
	return []checkID{checkVersion, checkVerify, checkGenerated}
}

// liveTools returns the Dafny binary and the fact extractor plugin, or skips the test.
func liveTools(t *testing.T) (dafny, plugin string) {
	t.Helper()
	dafny, plugin = os.Getenv(envDafny), os.Getenv(envPlugin)
	if dafny == "" || plugin == "" {
		t.Skipf("set %s to the pinned Dafny binary and %s to the built plugin to run this test", envDafny, envPlugin)
	}
	return dafny, plugin
}

// liveOptions are the options of a live check of one folder.
func liveOptions(t *testing.T, dir string) options {
	t.Helper()
	dafny, plugin := liveTools(t)
	return options{
		dir: dir, dafny: dafny, plugin: plugin, goModuleName: fixtureModule, resourceLimit: defaultResourceLimit,
	}
}

// recordedFacts reads a facts recording. A recording of null means that Dafny stopped before the
// extractor ran.
func recordedFacts(t *testing.T, path string) *facts {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no recording %s; run the live test with %s=1: %v", path, envUpdate, err)
	}
	if strings.TrimSpace(string(data)) == noFacts {
		return nil
	}
	f, err := parseFacts(data)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// factsRecording is the recorded form of facts: null when there are none.
func factsRecording(t *testing.T, f *facts) string {
	t.Helper()
	if f == nil {
		return noFacts + "\n"
	}
	data, err := encodeFacts(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func caseNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatalf("read the cases: %v", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names
}

// buildCase lays out one case as a component folder: the base dafny folder, the case's dafny
// files over it, its tree beside the dafny folder, and its symlink.
func buildCase(t *testing.T, name string) (string, fixtureCase) {
	t.Helper()
	caseDir := filepath.Join(casesDir, name)
	var spec fixtureCase
	if err := readJSON(filepath.Join(caseDir, caseFile), &spec); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), componentName)
	dafnyDir := filepath.Join(root, dafnyFolder)
	copyTree(t, baseDir, dafnyDir)
	copyTree(t, filepath.Join(caseDir, dafnyFolder), dafnyDir)
	copyTree(t, filepath.Join(caseDir, treeDir), root)
	if spec.Symlink != nil {
		if err := os.Symlink(spec.Symlink.Target, filepath.Join(dafnyDir, spec.Symlink.Name)); err != nil {
			t.Skipf("this host cannot make a symlink: %v", err)
		}
	}
	return dafnyDir, spec
}

// copyTree copies the regular files under from into to. A missing from copies nothing.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), dirPerm)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, filePerm)
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("copy %s: %v", from, err)
	}
}

// baseLock is the lock of the base component, from its recorded facts: every case is checked
// against it.
func baseLock(t *testing.T) map[string]string {
	t.Helper()
	c, problems, err := loadComponent(baseDir)
	if err == nil && len(problems) == 0 {
		problems = c.useFacts(recordedFacts(t, baseFacts))
	}
	if err != nil || len(problems) > 0 {
		t.Fatalf("load the base component: %v %v", problems, err)
	}
	return c.digests()
}

func caseApprovals(t *testing.T, name string) (string, []approval) {
	t.Helper()
	path := filepath.Join(casesDir, name, approvedFile)
	if _, err := os.Stat(path); err != nil {
		return "", nil
	}
	approvals, err := readApprovals(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, approvals
}

// checkIDs returns the sorted set of rules that the problems break.
func checkIDs(problems []problem) []checkID {
	ids := make([]checkID, 0, len(problems))
	for _, p := range problems {
		ids = append(ids, p.check)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func wantIDs(want, drop []checkID) []checkID {
	var ids []checkID
	for _, id := range want {
		if !slices.Contains(drop, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func readRecording(t *testing.T, name, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(casesDir, name, file)) // #nosec G304 -- a fixture of this package.
	if err != nil {
		t.Fatalf("no recording %s; run the live test with %s=1: %v", file, envUpdate, err)
	}
	return string(data)
}

// TestFixtureCases runs every rule except the live ones on each escape fixture, from the recorded
// facts, and checks the recorded Dafny reports with the approved list.
func TestFixtureCases(t *testing.T) {
	t.Parallel()
	lock := baseLock(t)
	for _, name := range caseNames(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, spec := buildCase(t, name)
			c, problems, err := loadComponent(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(problems) == 0 {
				problems = caseFacts(t, c, name)
			}
			if c.model != nil {
				_, approvals := caseApprovals(t, name)
				problems = append(problems, c.staticProblems(lock)...)
				csvReport, auditReport := readRecording(t, name, verifyFile), readRecording(t, name, auditFile)
				problems = append(problems, c.reportProblems(csvReport, auditReport, approvals)...)
			}
			if got, want := checkIDs(problems), wantIDs(spec.Want, liveOnly()); !slices.Equal(got, want) {
				t.Fatalf("%s: rules %v, want %v; problems:\n%v", spec.Description, got, want, problems)
			}
		})
	}
}

// caseFacts gives the component the recorded facts of a case and returns the problems that stop
// the check there.
func caseFacts(t *testing.T, c *component, name string) []problem {
	t.Helper()
	f := recordedFacts(t, filepath.Join(casesDir, name, factsFile))
	if f == nil {
		return []problem{{checkStructure, "", 0, "dafny resolve stopped before the facts"}}
	}
	return c.useFacts(f)
}

// TestFixtureCasesLive runs the pinned Dafny binary on each escape fixture. It checks every rule
// and that the recorded reports match the live ones; with EXAIX_GO_FORMALGATE_UPDATE=1 it
// rewrites the recordings instead.
func TestFixtureCasesLive(t *testing.T) {
	t.Parallel()
	liveTools(t)
	update := os.Getenv(envUpdate) == "1"
	base, err := check(context.Background(), liveOptions(t, baseDir))
	if err != nil || len(base.problems) > 0 {
		t.Fatalf("the base component fails: %v %v", base.problems, err)
	}
	compareFile(t, baseFacts, factsRecording(t, base.facts), update)
	lockPath := filepath.Join(t.TempDir(), lockFile)
	data, err := json.Marshal(baseLock(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, data, filePerm); err != nil {
		t.Fatal(err)
	}
	slots := make(chan struct{}, liveSlots)
	for _, name := range caseNames(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			runLiveCase(t, name, lockPath, update)
		})
	}
}

// runLiveCase checks one fixture with the Dafny binary and compares or rewrites its recordings.
func runLiveCase(t *testing.T, name, lockPath string, update bool) {
	t.Helper()
	dir, spec := buildCase(t, name)
	opts := liveOptions(t, dir)
	opts.approvedPath, _ = caseApprovals(t, name)
	opts.lockPath = lockPath
	result, err := check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := checkIDs(result.problems), wantIDs(spec.Want, nil); !slices.Equal(got, want) {
		t.Fatalf("%s: rules %v, want %v; problems:\n%v", spec.Description, got, want, result.problems)
	}
	if !folderStopped(result.problems) {
		compareFile(t, filepath.Join(casesDir, name, factsFile), factsRecording(t, result.facts), update)
	}
	if result.audit == "" && result.csv == "" {
		return
	}
	compareFile(t, filepath.Join(casesDir, name, verifyFile), reducedCSV(result.csv), update)
	compareFile(t, filepath.Join(casesDir, name, auditFile), result.audit, update)
}

// folderStopped reports whether a folder problem stopped the check before Dafny ran.
func folderStopped(problems []problem) bool {
	return slices.ContainsFunc(problems, func(p problem) bool { return p.check == checkFolder })
}

// compareFile compares a recording with its live form, or rewrites it when update is set.
func compareFile(t *testing.T, path, live string, update bool) {
	t.Helper()
	if update {
		if err := os.WriteFile(path, []byte(live), filePerm); err != nil {
			t.Fatal(err)
		}
		return
	}
	recorded, err := os.ReadFile(path) // #nosec G304 -- a fixture of this package.
	if err != nil || string(recorded) != live {
		t.Fatalf("%s differs from the live output; rerun with %s=1: %v", path, envUpdate, err)
	}
}

// reducedCSV keeps the name and outcome columns of a verification report, sorted, so that a
// recording does not change with durations, resource counts or seeds.
func reducedCSV(report string) string {
	outcomes := csvOutcomes(report)
	rows := make([]string, 0, len(outcomes))
	for name, outcome := range outcomes {
		rows = append(rows, name+correctnessSuffix+","+outcome)
	}
	slices.Sort(rows)
	return strings.Join(append([]string{csvHeader}, rows...), "\n") + "\n"
}

// TestLoadComponentRejectsALinkedFolder pins that the gate does not follow a dafny folder or a
// component folder that is a symbolic link out of the component.
func TestLoadComponentRejectsALinkedFolder(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), dafnyFolder)
	copyTree(t, baseDir, outside)
	for _, link := range []string{dafnyFolder, ""} {
		root := filepath.Join(t.TempDir(), componentName)
		target, at := outside, filepath.Join(root, dafnyFolder)
		if link == "" {
			target, at = filepath.Dir(outside), root
		}
		if err := os.MkdirAll(filepath.Dir(at), dirPerm); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Skipf("this host cannot make a symlink: %v", err)
		}
		c, problems, err := loadComponent(filepath.Join(root, dafnyFolder))
		if err != nil || c.model != nil || len(problems) != 1 || problems[0].check != checkFolder {
			t.Errorf("link at %s: problems = %v, err = %v, want one folder problem", at, problems, err)
		}
	}
}
