package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	internalDirPrefix = "internal/"
	raceEnvName       = "RACE"
	raceEnabledValue  = "1"
	goTestSubcommand  = "test"
	goBuildSubcommand = "build"
	goListSubcommand  = "list"
)

var errStepNotEligible = errors.New("staged paths require full check")

// goListPackage holds the minimal go list -json fields needed for internal reverse-dependency selection.
type goListPackage struct {
	ImportPath   string   `json:"ImportPath"`
	Dir          string   `json:"Dir"`
	RelDir       string   `json:"-"`
	Imports      []string `json:"Imports"`
	TestImports  []string `json:"TestImports"`
	XTestImports []string `json:"XTestImports"`
	Module       *struct {
		Path string `json:"Path"`
	} `json:"Module"`
}

// stepInternalOnly reports whether paths is non-empty and every path sits under internal/ outside
// verified components and adapters, so a fast step gate can skip unrelated cmd/exaix binary tests.
func stepInternalOnly(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, internalDirPrefix) || isVerifiedPath(p) {
			return false
		}
	}
	return true
}

// runStepGate runs the fast step-level gate for docs-only or internal-only changes, and falls back
// to the full make check for cmd/, tools/, verified adapters, module files, or empty change sets.
func runStepGate(makeCommand, goCommand, baseRef string, staticTargets []string) error {
	paths, err := stepPaths(baseRef)
	if err != nil {
		return err
	}
	if docsOnly(paths) {
		return runDocOnlyGate(makeCommand, goCommand, paths)
	}
	if !stepInternalOnly(paths) {
		if runErr := run(nil, makeCommand, makeNoPrintDirFlag, makeCheckTarget); runErr != nil {
			return runErr
		}
		return verifyStaged(makeCommand)
	}
	affected, err := selectAffectedInternalPackages(".", goCommand, paths)
	if err != nil {
		return err
	}
	if len(affected) == 0 {
		if runErr := run(nil, makeCommand, makeNoPrintDirFlag, makeCheckTarget); runErr != nil {
			return runErr
		}
		return verifyStaged(makeCommand)
	}
	fmt.Printf("gaterun: internal-only step; running %d static gates, %d affected packages, and go build ./...\n",
		len(staticTargets), len(affected))
	steps := buildFastStepList(makeCommand, goCommand, staticTargets, affected)
	if err := runSteps(steps, time.Now, os.Stdout); err != nil {
		return err
	}
	return verifyStaged(makeCommand)
}

func buildFastStepList(makeCommand, goCommand string, staticTargets, affected []string) []step {
	steps := makeSteps(makeCommand, staticTargets)
	testArgs := []string{goTestSubcommand}
	if os.Getenv(raceEnvName) == raceEnabledValue {
		testArgs = append(testArgs, "-race")
	}
	testArgs = append(testArgs, affected...)
	testEnv := []string{goWorkOffEnv, cgoEnabledEnv}
	steps = append(steps, step{
		name: "test-affected",
		run:  func() error { return run(testEnv, goCommand, testArgs...) },
	})
	buildEnv := []string{goWorkOffEnv, cgoDisabledEnv}
	steps = append(steps, step{
		name: "build-compile",
		run:  func() error { return run(buildEnv, goCommand, goBuildSubcommand, "./...") },
	})
	return steps
}

func checkStepEligible() error {
	paths, err := stagedPaths()
	if err != nil {
		return err
	}
	if !stepInternalOnly(paths) {
		return errStepNotEligible
	}
	return nil
}

func stepPaths(baseRef string) ([]string, error) {
	staged, err := stagedPaths()
	if err != nil {
		return nil, err
	}
	if baseRef == "" {
		return staged, nil
	}
	committed, err := diffPathsSince(baseRef)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(staged)+len(committed))
	merged := make([]string, 0, len(staged)+len(committed))
	for _, p := range append(staged, committed...) {
		if !seen[p] {
			seen[p] = true
			merged = append(merged, p)
		}
	}
	sort.Strings(merged)
	return merged, nil
}

func diffPathsSince(baseRef string) ([]string, error) {
	// #nosec G204 G702 -- baseRef is an operator-supplied git revision passed as a single range argument.
	command := exec.CommandContext(
		context.Background(), "git", "diff", "--name-only", "--no-renames", "-z", baseRef+"..HEAD",
	)
	var out bytes.Buffer
	command.Stdout, command.Stderr = &out, os.Stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("list paths since %s: %w", baseRef, err)
	}
	var paths []string
	for p := range strings.SplitSeq(out.String(), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

func selectAffectedInternalPackages(root, goCommand string, paths []string) ([]string, error) {
	modPath, pkgs, err := listModulePackages(root, goCommand)
	if err != nil {
		return nil, err
	}
	return computeAffectedInternalPackages(modPath, pkgs, paths), nil
}

func listModulePackages(root, goCommand string) (string, []goListPackage, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", nil, err
	}
	// #nosec G204 G702 -- goCommand comes from the Makefile GO variable with fixed go list arguments.
	command := exec.CommandContext(context.Background(), goCommand, goListSubcommand, "-json", "./...")
	command.Dir = absRoot
	command.Env = append(os.Environ(), goWorkOffEnv)
	var out bytes.Buffer
	command.Stdout, command.Stderr = &out, os.Stderr
	if err := command.Run(); err != nil {
		return "", nil, fmt.Errorf("go list module packages: %w", err)
	}
	return decodePackageList(absRoot, &out)
}

func decodePackageList(absRoot string, r io.Reader) (string, []goListPackage, error) {
	dec := json.NewDecoder(r)
	var pkgs []goListPackage
	var modPath string
	for {
		var pkg goListPackage
		err := dec.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, fmt.Errorf("decode go list json: %w", err)
		}
		if modPath == "" && pkg.Module != nil {
			modPath = pkg.Module.Path
		}
		if rel, relErr := filepath.Rel(absRoot, pkg.Dir); relErr == nil {
			pkg.RelDir = filepath.ToSlash(rel)
		}
		pkgs = append(pkgs, pkg)
	}
	return modPath, pkgs, nil
}

// Return sorted relative package paths for every internal package owning a changed path
// plus every internal package that directly or transitively imports it.
func computeAffectedInternalPackages(modPath string, pkgs []goListPackage, paths []string) []string {
	internalPrefix := modPath + "/" + internalDirPrefix
	internalPkgs, revDeps := buildInternalReverseGraph(internalPrefix, pkgs)
	affected := seedChangedPackages(internalPkgs, paths)
	if len(affected) == 0 {
		return nil
	}
	expandReverseDeps(affected, revDeps)
	return formatAffectedRelDirs(internalPkgs, affected)
}

func buildInternalReverseGraph(
	internalPrefix string, pkgs []goListPackage,
) (internalPkgs []goListPackage, revDeps map[string][]string) {
	revDeps = map[string][]string{}
	for _, pkg := range pkgs {
		if !strings.HasPrefix(pkg.ImportPath, internalPrefix) {
			continue
		}
		internalPkgs = append(internalPkgs, pkg)
		for _, imp := range packageAllImports(pkg) {
			if strings.HasPrefix(imp, internalPrefix) {
				revDeps[imp] = append(revDeps[imp], pkg.ImportPath)
			}
		}
	}
	return internalPkgs, revDeps
}

func packageAllImports(pkg goListPackage) []string {
	total := len(pkg.Imports) + len(pkg.TestImports) + len(pkg.XTestImports)
	all := make([]string, 0, total)
	all = append(all, pkg.Imports...)
	all = append(all, pkg.TestImports...)
	all = append(all, pkg.XTestImports...)
	return all
}

func seedChangedPackages(internalPkgs []goListPackage, paths []string) map[string]bool {
	affected := map[string]bool{}
	for _, changed := range paths {
		owner := owningPackage(internalPkgs, changed)
		if owner != "" {
			affected[owner] = true
		}
	}
	return affected
}

func owningPackage(pkgs []goListPackage, changed string) string {
	bestLen := -1
	bestImport := ""
	for _, pkg := range pkgs {
		prefix := pkg.RelDir + "/"
		if strings.HasPrefix(changed, prefix) && len(pkg.RelDir) > bestLen {
			bestLen = len(pkg.RelDir)
			bestImport = pkg.ImportPath
		}
	}
	return bestImport
}

func expandReverseDeps(affected map[string]bool, revDeps map[string][]string) {
	queue := make([]string, 0, len(affected))
	for imp := range affected {
		queue = append(queue, imp)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, parent := range revDeps[cur] {
			if !affected[parent] {
				affected[parent] = true
				queue = append(queue, parent)
			}
		}
	}
}

func formatAffectedRelDirs(internalPkgs []goListPackage, affected map[string]bool) []string {
	out := make([]string, 0, len(affected))
	for _, pkg := range internalPkgs {
		if affected[pkg.ImportPath] {
			out = append(out, "./"+pkg.RelDir)
		}
	}
	slices.Sort(out)
	return out
}
