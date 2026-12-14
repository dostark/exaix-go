package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// forbiddenOptions are the Dafny options that would let a file or a setting outside the dafny
// folder change what is verified.
func forbiddenOptions() []string {
	return []string{
		"--library", "--standard-libraries", "--prelude", "--solver-path", "--allow-warnings",
		"--project", "--boogie", "--verify-included-files",
	}
}

func TestArgumentVectorsAreFixed(t *testing.T) {
	t.Parallel()
	c, problems, err := loadComponent(baseDir)
	if err != nil || len(problems) > 0 {
		t.Fatalf("load the base component: %v %v", problems, err)
	}
	if !slices.IsSorted(c.files) {
		t.Fatalf("files %v are not sorted", c.files)
	}
	r := &runner{resourceLimit: defaultResourceLimit, goModuleName: fixtureModule}
	verify := r.verifyArgs(c.files, "/scratch/verify.csv")
	translate := r.translateArgs(c.files, "/scratch/out")
	resolve := r.resolveArgs(c.files, "/scratch/facts.json")
	for name, args := range map[string][]string{
		"resolve": resolve, "verify": verify, "audit": auditArgs(c.files), "translate": translate,
	} {
		checkVector(t, name, args, c.files)
	}
	if !slices.Contains(verify, string(optResourceLimit)) || !slices.Contains(translate, string(optNoRuntime)) {
		t.Fatalf("verify %v or translate %v lacks a fixed option", verify, translate)
	}
}

// checkVector requires the folder files in order and no forbidden option or other file.
func checkVector(t *testing.T, name string, args, files []string) {
	t.Helper()
	for _, arg := range args {
		for _, bad := range forbiddenOptions() {
			if strings.HasPrefix(arg, bad) {
				t.Errorf("%s passes %s", name, arg)
			}
		}
		if strings.HasSuffix(arg, dafnySuffix) && !slices.Contains(files, arg) {
			t.Errorf("%s passes %s, which is not a file of the folder", name, arg)
		}
	}
	start := slices.Index(args, files[0])
	if start < 0 || start+len(files) > len(args) || !slices.Equal(args[start:start+len(files)], files) {
		t.Errorf("%s %v does not pass the folder files %v in order", name, args, files)
	}
}

func TestCSVOutcomes(t *testing.T) {
	t.Parallel()
	report := "TestResult.DisplayName,TestResult.Outcome,TestResult.Duration\n" +
		"M.Witness (correctness),Passed,00:00:00.1\n" +
		"M.Other (correctness),Failed,00:00:00.2\n" +
		"M.Wellformed (well-formedness),Passed,0\n"
	got := csvOutcomes(report)
	want := map[string]string{"M.Witness": outcomePassed, "M.Other": "Failed"}
	if len(got) != len(want) || got["M.Witness"] != want["M.Witness"] || got["M.Other"] != want["M.Other"] {
		t.Fatalf("csvOutcomes = %v, want %v", got, want)
	}
}

func TestCompareTrees(t *testing.T) {
	t.Parallel()
	want := map[string]string{"a/a.go": "x", "b/b.go": "y", "m.dtr": "z"}
	have := map[string]string{"a/a.go": "x", "b/b.go": "changed", "c/c.go": "extra"}
	problems := compareTrees(want, have)
	got := make([]string, 0, len(problems))
	for _, p := range problems {
		got = append(got, p.file)
	}
	slices.Sort(got)
	if reported := []string{"b/b.go", "c/c.go", "m.dtr"}; !slices.Equal(got, reported) {
		t.Fatalf("compareTrees reports %v, want %v", got, reported)
	}
}

func TestReadTreeReportsAFileThatIsNotRegular(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"dafny/a.dfy", "Pkg/Pkg.go", "extra.go"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), dirPerm); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), filePerm); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("extra.go", filepath.Join(dir, "link.go")); err != nil {
		t.Fatal(err)
	}
	tree, problems, err := readTree(dir, dafnyFolder, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	names := slices.Sorted(maps.Keys(tree))
	if want := []string{"Pkg/Pkg.go", "extra.go"}; !slices.Equal(names, want) {
		t.Fatalf("tree = %v, want %v", names, want)
	}
	if len(problems) != 1 || problems[0].file != "link.go" {
		t.Fatalf("problems = %v, want one for link.go", problems)
	}
	if isTranslated("runlifecycle.go") || !isTranslated("Pkg/Pkg.go") || !isTranslated("m-go.dtr") {
		t.Fatal("isTranslated keeps the package folders and the record, not the top-level Go file")
	}
}
