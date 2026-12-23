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
	"sync"
	"time"
)

const (
	internalDirPrefix    = "internal/"
	raceEnvName          = "RACE"
	raceEnabledValue     = "1"
	goTestSubcommand     = "test"
	goBuildSubcommand    = "build"
	goListSubcommand     = "list"
	goRunSubcommand      = "run"
	checkIndexTarget     = "check-index"
	inventoryCloseTarget = "inventory-close"
	tidyTarget           = "tidy"
	lintTarget           = "lint"
	parallelGateWorkers  = 4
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

// splitFastStepPaths separates paths into non-verified internal paths and document paths.
// It returns ok=true only when every path sits in one of those buckets and at least one
// internal path is present.
func splitFastStepPaths(paths []string) (internalPaths, docPaths []string, ok bool) {
	for _, p := range paths {
		switch {
		case strings.HasPrefix(p, internalDirPrefix) && !isVerifiedPath(p):
			internalPaths = append(internalPaths, p)
		case isDocument(p):
			docPaths = append(docPaths, p)
		default:
			return nil, nil, false
		}
	}
	if len(internalPaths) == 0 {
		return nil, nil, false
	}
	return internalPaths, docPaths, true
}

// stepNeedsInventoryClose reports whether any changed path touches a package checked by inventory-close.
func stepNeedsInventoryClose(paths []string) bool {
	prefixes := []string{
		"internal/core/l0/",
		"internal/core/l1/",
		"internal/schemas/",
		"internal/leaf/",
		"internal/platform/configstore/",
	}
	for _, p := range paths {
		for _, prefix := range prefixes {
			if strings.HasPrefix(p, prefix) {
				return true
			}
		}
	}
	return false
}

// filterFastStepStaticTargets drops tidy, full multi-module lint, and unrelated inventory-close from
// internal-only step runs; scoped lint on affected packages runs separately.
func filterFastStepStaticTargets(targets, paths []string) []string {
	needInvClose := stepNeedsInventoryClose(paths)
	filtered := make([]string, 0, len(targets))
	for _, target := range targets {
		if target == tidyTarget || target == lintTarget {
			continue
		}
		if target == inventoryCloseTarget && !needInvClose {
			continue
		}
		filtered = append(filtered, target)
	}
	return filtered
}

// runStepGate runs the fast step-level gate for docs-only or internal-plus-docs changes, and falls
// back to the full make check for cmd/, tools/, verified adapters, module files, or empty change sets.
func runStepGate(makeCommand, goCommand, baseRef string, staticTargets []string) error {
	paths, err := stepPaths(baseRef)
	if err != nil {
		return err
	}
	if docsOnly(paths) {
		return runDocOnlyGate(makeCommand, goCommand, paths)
	}
	return runFastStepForPaths(makeCommand, goCommand, staticTargets, paths)
}

func runFastStepForPaths(makeCommand, goCommand string, staticTargets, paths []string) error {
	internalPaths, docPaths, ok := splitFastStepPaths(paths)
	if !ok {
		return runFullCheckAndVerify(makeCommand)
	}
	affected, err := selectAffectedInternalPackages(".", goCommand, internalPaths)
	if err != nil {
		return err
	}
	if len(affected) == 0 {
		return runFullCheckAndVerify(makeCommand)
	}
	docSteps, err := fastStepDocSteps(goCommand, docPaths)
	if err != nil {
		return err
	}
	filtered := filterFastStepStaticTargets(staticTargets, internalPaths)
	fmt.Printf("gaterun: fast step; running %d static gates (parallel), scoped lint, %d affected packages\n",
		len(filtered), len(affected))
	if err := executeFastStep(makeCommand, goCommand, filtered, affected, docSteps); err != nil {
		return err
	}
	return verifyStaged(makeCommand)
}

func fastStepDocSteps(goCommand string, docPaths []string) ([]step, error) {
	if len(docPaths) == 0 {
		return nil, nil
	}
	selected, err := selectDocTests(".", docPaths)
	if err != nil {
		return nil, err
	}
	return docTestSteps(goCommand, selected), nil
}

func runFullCheckAndVerify(makeCommand string) error {
	if runErr := run(nil, makeCommand, makeNoPrintDirFlag, makeCheckTarget); runErr != nil {
		return runErr
	}
	return verifyStaged(makeCommand)
}

func executeFastStep(makeCommand, goCommand string, staticTargets, affected []string, docSteps []step) error {
	begin := time.Now()
	parallelTargets := staticTargets
	if len(staticTargets) > 0 && staticTargets[0] == checkIndexTarget {
		if err := runSteps(makeSteps(makeCommand, staticTargets[:1]), time.Now, os.Stdout); err != nil {
			return err
		}
		parallelTargets = staticTargets[1:]
	}
	parallelSteps := append(makeSteps(makeCommand, parallelTargets), scopedLintSteps(goCommand, affected)...)
	if err := runParallelSteps(parallelSteps, parallelGateWorkers, time.Now, os.Stdout); err != nil {
		return err
	}
	tail := append(buildFastTailSteps(goCommand, affected), docSteps...)
	if err := runSteps(tail, time.Now, os.Stdout); err != nil {
		return err
	}
	return report(os.Stdout, "fast-step total: ok in %s\n", time.Since(begin).Round(durationPrecision))
}

func scopedLintSteps(goCommand string, affected []string) []step {
	baseEnv := []string{goWorkOffEnv}
	lintRunArgs := append([]string{goRunSubcommand, "./tools/lint", "run"}, affected...)
	lintFmtArgs := append([]string{goRunSubcommand, "./tools/lint", "fmt", "--diff"}, affected...)
	return []step{
		{
			name: "magicvalues",
			run:  func() error { return run(baseEnv, goCommand, goRunSubcommand, "./tools/magicvalues") },
		},
		{
			name: "lint-affected",
			run: func() error {
				if err := run(baseEnv, goCommand, lintRunArgs...); err != nil {
					return err
				}
				return run(baseEnv, goCommand, lintFmtArgs...)
			},
		},
	}
}

func buildFastTailSteps(goCommand string, affected []string) []step {
	testArgs := []string{goTestSubcommand}
	if os.Getenv(raceEnvName) == raceEnabledValue {
		testArgs = append(testArgs, "-race")
	}
	testArgs = append(testArgs, affected...)
	testEnv := []string{goWorkOffEnv, cgoEnabledEnv}
	buildEnv := []string{goWorkOffEnv, cgoDisabledEnv}
	return []step{
		{
			name: "test-affected",
			run:  func() error { return run(testEnv, goCommand, testArgs...) },
		},
		{
			name: "build-compile",
			run:  func() error { return run(buildEnv, goCommand, goBuildSubcommand, "./...") },
		},
	}
}

type parallelResult struct {
	name    string
	elapsed time.Duration
	err     error
}

// runParallelSteps executes independent read-only steps with bounded concurrency and reports results
// in deterministic order once the batch finishes.
func runParallelSteps(steps []step, workers int, now func() time.Time, out io.Writer) error {
	if len(steps) == 0 {
		return nil
	}
	begin := now()
	results := make([]parallelResult, len(steps))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for idx, current := range steps {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, s step) {
			defer wg.Done()
			defer func() { <-sem }()
			start := now()
			err := s.run()
			results[i] = parallelResult{
				name:    s.name,
				elapsed: now().Sub(start).Round(durationPrecision),
				err:     err,
			}
		}(idx, current)
	}
	wg.Wait()
	return reportParallelResults(results, now().Sub(begin).Round(durationPrecision), out)
}

func reportParallelResults(results []parallelResult, wall time.Duration, out io.Writer) error {
	var firstErr error
	for _, res := range results {
		if res.err != nil {
			_ = report(out, "gate %s: failed (%s)\n", res.name, res.elapsed)
			if firstErr == nil {
				firstErr = fmt.Errorf("gate %s: %w", res.name, res.err)
			}
			continue
		}
		if err := report(out, "gate %s: ok (%s)\n", res.name, res.elapsed); err != nil {
			return err
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return report(out, "parallel gates: ok, %d in %s\n", len(results), wall)
}

func checkStepEligible() error {
	paths, err := stagedPaths()
	if err != nil {
		return err
	}
	if _, _, ok := splitFastStepPaths(paths); !ok {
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
