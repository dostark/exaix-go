// Command gaterun runs the local gate targets one at a time and reports how long each one took.
// For a staged tree that changes only documents, precommit runs the document gates and the tests
// that read the staged documents instead of the full list.
//
// Boundary: tool. It runs make, git and go in the working directory and writes only to standard
// output and standard error.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const (
	exitFailure            = 1
	exitUsage              = 2
	durationPrecision      = 100 * time.Millisecond
	markdownSuffix         = ".md"
	goWorkOffEnv           = "GOWORK=off"
	cgoEnabledEnv          = "CGO_ENABLED=1"
	cgoDisabledEnv         = "CGO_ENABLED=0"
	makeCheckTarget        = "check"
	makeVerifyTarget       = "verify"
	makeNoPrintDirFlag     = "--no-print-directory"
	verifyComponentsArg    = "VERIFY_COMPONENTS="
	verifiedDirPrefix      = "internal/verified/"
	lockFileSuffix         = ".lock.json"
	approvedFileSuffix     = ".approved.json"
	adapterReachability    = "internal/core/l0/reachability.go"
	adapterDecision        = "internal/core/l0/decision.go"
	adapterRunState        = "internal/core/l0/run_state.go"
	adapterPolicy          = "internal/core/l0/policy.go"
	adapterDispatch        = "internal/core/l0/dispatch.go"
	adapterPlanningTools   = "internal/core/l0/planning_tools.go"
	adapterToolConfinement = "internal/core/l0/tool_confinement.go"
	componentReachability  = "reachability"
	componentDecision      = "decision"
	componentLifecycle     = "lifecycle"
	componentPolicy        = "policy"
	componentDispatch      = "dispatch"
	componentTooloffer     = "tooloffer"
	componentConfinement   = "confinement"
)

var errUsage = errors.New("usage: gaterun run [-make <make>] <target>... | " +
	"gaterun precommit [-make <make>] [-go <go>] [<static-target>...] | gaterun verify-staged [-make <make>] | " +
	"gaterun step [-make <make>] [-go <go>] [-base <ref>] <static-target>... | gaterun step-eligible")

// step is one gate: the name the report prints and the function that runs it.
type step struct {
	name string
	run  func() error
}

func main() {
	if err := dispatch(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gaterun:", err)
		if errors.Is(err, errUsage) {
			os.Exit(exitUsage)
		}
		os.Exit(exitFailure)
	}
}

func dispatch(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	makeCommand := flags.String("make", "make", "the make command that runs a gate target")
	goCommand := flags.String("go", "go", "the go command that runs the selected tests")
	baseRef := flags.String("base", "", "optional git base revision for step change detection")
	if err := flags.Parse(args[1:]); err != nil {
		return errUsage
	}
	switch args[0] {
	case "run":
		if flags.NArg() == 0 {
			return errUsage
		}
		return runSteps(makeSteps(*makeCommand, flags.Args()), time.Now, os.Stdout)
	case "precommit":
		return precommit(*makeCommand, *goCommand, flags.Args())
	case "verify-staged":
		if flags.NArg() != 0 {
			return errUsage
		}
		return verifyStaged(*makeCommand)
	case "step":
		if flags.NArg() == 0 {
			return errUsage
		}
		return runStepGate(*makeCommand, *goCommand, *baseRef, flags.Args())
	case "step-eligible":
		if flags.NArg() != 0 {
			return errUsage
		}
		return checkStepEligible()
	default:
		return errUsage
	}
}

func adapterComponent(path string) (string, bool) {
	switch path {
	case adapterReachability:
		return componentReachability, true
	case adapterDecision:
		return componentDecision, true
	case adapterRunState:
		return componentLifecycle, true
	case adapterPolicy:
		return componentPolicy, true
	case adapterDispatch:
		return componentDispatch, true
	case adapterPlanningTools:
		return componentTooloffer, true
	case adapterToolConfinement:
		return componentConfinement, true
	default:
		return "", false
	}
}

func isVerifiedPath(path string) bool {
	if strings.HasPrefix(path, verifiedDirPrefix) {
		return true
	}
	_, ok := adapterComponent(path)
	return ok
}

func verifiedComponentForPath(path string) (string, bool) {
	if comp, ok := adapterComponent(path); ok {
		return comp, true
	}
	rest, ok := strings.CutPrefix(path, verifiedDirPrefix)
	if !ok || rest == "" {
		return "", false
	}
	if comp, _, hasSlash := strings.Cut(rest, "/"); hasSlash {
		if comp != "" && !strings.HasPrefix(comp, ".") {
			return comp, true
		}
		return "", false
	}
	for _, suffix := range []string{lockFileSuffix, approvedFileSuffix} {
		if comp, found := strings.CutSuffix(rest, suffix); found && comp != "" && !strings.HasPrefix(comp, ".") {
			return comp, true
		}
	}
	return "", false
}

// verifiedComponentsForPaths returns the sorted verified component names touched by paths, or
// full=true when a staged path under internal/verified/ cannot be mapped cleanly to a component.
func verifiedComponentsForPaths(paths []string) ([]string, bool) {
	seen := make(map[string]struct{})
	for _, path := range paths {
		if !isVerifiedPath(path) {
			continue
		}
		comp, ok := verifiedComponentForPath(path)
		if !ok {
			return nil, true
		}
		seen[comp] = struct{}{}
	}
	if len(seen) == 0 {
		return nil, false
	}
	components := make([]string, 0, len(seen))
	for comp := range seen {
		components = append(components, comp)
	}
	slices.Sort(components)
	return components, false
}

func verifyStaged(makeCommand string) error {
	paths, err := stagedPaths()
	if err != nil {
		return err
	}
	components, full := verifiedComponentsForPaths(paths)
	if !full && len(components) == 0 {
		return nil
	}
	if full {
		return run(nil, makeCommand, makeNoPrintDirFlag, makeVerifyTarget)
	}
	return run(nil, makeCommand, makeNoPrintDirFlag, makeVerifyTarget,
		verifyComponentsArg+strings.Join(components, " "))
}

// docGates are the make targets that check documents without running the Go suite.
func docGates() []string {
	return []string{"check-index", "agentsdoc", "docs-check"}
}

// precommit runs the document gate when only documents are staged, the fast step gate when only
// non-verified internal packages (and optional documents) are staged, or the full check otherwise.
// It never writes the check stamp, so a later commit of code runs the appropriate gate list.
func precommit(makeCommand, goCommand string, stepStaticTargets []string) error {
	paths, err := stagedPaths()
	if err != nil {
		return err
	}
	if docsOnly(paths) {
		return runDocOnlyGate(makeCommand, goCommand, paths)
	}
	if len(stepStaticTargets) > 0 {
		if _, _, ok := splitFastStepPaths(paths); ok {
			return runFastStepForPaths(makeCommand, goCommand, stepStaticTargets, paths)
		}
	}
	return runFullCheckAndVerify(makeCommand)
}

func docTestSteps(goCommand string, selected []packageTests) []step {
	testEnv := []string{goWorkOffEnv, cgoEnabledEnv}
	steps := make([]step, 0, len(selected))
	for _, args := range testCommands(selected) {
		steps = append(steps, step{
			name: goCommand + " " + strings.Join(args, " "),
			run:  func() error { return run(testEnv, goCommand, args...) },
		})
	}
	return steps
}

func runDocOnlyGate(makeCommand, goCommand string, paths []string) error {
	selected, err := selectDocTests(".", paths)
	if err != nil {
		return err
	}
	fmt.Printf("gaterun: only documents are staged; running the document gates and the tests of %d packages\n",
		len(selected))
	steps := append(makeSteps(makeCommand, docGates()), docTestSteps(goCommand, selected)...)
	if err := runSteps(steps, time.Now, os.Stdout); err != nil {
		return err
	}
	return verifyStaged(makeCommand)
}

// docsOnly reports whether every staged path is a document that no build or test consumes as
// input. Test data, fixtures and package READMEs are not documents here.
func docsOnly(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if !isDocument(path) {
			return false
		}
	}
	return true
}

func isDocument(path string) bool {
	if path == "README.md" || path == "AGENTS.md" {
		return true
	}
	if !strings.HasSuffix(path, markdownSuffix) {
		return false
	}
	return strings.HasPrefix(path, "docs/") || strings.HasPrefix(path, ".agents/")
}

func makeSteps(makeCommand string, targets []string) []step {
	steps := make([]step, 0, len(targets))
	for _, target := range targets {
		steps = append(steps, step{
			name: target,
			run:  func() error { return run(nil, makeCommand, "--no-print-directory", target) },
		})
	}
	return steps
}

// runSteps runs each step in order, prints its duration and stops at the first failure.
func runSteps(steps []step, now func() time.Time, out io.Writer) error {
	begin := now()
	previous := begin
	for _, current := range steps {
		err := current.run()
		end := now()
		elapsed := end.Sub(previous).Round(durationPrecision)
		previous = end
		if err != nil {
			return errors.Join(report(out, "gate %s: failed (%s)\n", current.name, elapsed),
				fmt.Errorf("gate %s: %w", current.name, err))
		}
		if err := report(out, "gate %s: ok (%s)\n", current.name, elapsed); err != nil {
			return err
		}
	}
	return report(out, "gates: ok, %d in %s\n", len(steps), previous.Sub(begin).Round(durationPrecision))
}

func report(out io.Writer, format string, args ...any) error {
	_, err := fmt.Fprintf(out, format, args...)
	return err
}

// stagedPaths lists every staged path. A rename is listed as its deleted and its added path.
func stagedPaths() ([]string, error) {
	// #nosec G204 -- The arguments are fixed git options.
	command := exec.CommandContext(context.Background(), "git", "diff", "--cached", "--name-only", "--no-renames", "-z")
	var out bytes.Buffer
	command.Stdout, command.Stderr = &out, os.Stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("list staged paths: %w", err)
	}
	var paths []string
	for path := range strings.SplitSeq(out.String(), "\x00") {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func run(extraEnv []string, name string, args ...string) error {
	// #nosec G204 G702 -- name is the make or go command of the Makefile, and args are gate targets or go test flags.
	command := exec.CommandContext(context.Background(), name, args...)
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	if len(extraEnv) > 0 {
		command.Env = append(os.Environ(), extraEnv...)
	}
	return command.Run()
}
