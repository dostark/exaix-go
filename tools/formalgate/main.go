// Command formalgate checks the dafny folder of one formal component as make verify does: the
// folder, include, import, token, body and witness rules, the canonical lock, then dafny verify
// and dafny audit with the approved list, and for a refining module a fresh translation that
// must match the committed Go tree. It is a prototype of the formal-layer gate.
//
// Boundary: tool. It reads the dafny folder, the lock and the approved list, runs the pinned
// Dafny binary in that folder, writes only to a temporary folder and to standard output and
// standard error.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Exit codes.
const (
	exitFailure = 1
	exitUsage   = 2
)

// Names.
const (
	commandCheck  = "check"
	commandDigest = "digest"
	defaultDafny  = "dafny"
	scratchPrefix = "formalgate-"
	jsonIndent    = "  "
)

var (
	errUsage = errors.New("usage: formalgate check [-dafny path] [-static] [-lock file] [-approved file] " +
		"[-go-module-name name] [-resource-limit n] <dafny-folder> | formalgate digest <dafny-folder>")
	errProblems = errors.New("the formal component breaks the rules above")
)

// options are the inputs of one check.
type options struct {
	dir           string
	dafny         string
	static        bool
	lockPath      string
	approvedPath  string
	goModuleName  string
	resourceLimit int
}

func main() {
	if err := dispatch(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "formalgate:", err)
		if errors.Is(err, errUsage) {
			os.Exit(exitUsage)
		}
		os.Exit(exitFailure)
	}
}

func dispatch(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	opts := options{}
	flags.StringVar(&opts.dafny, "dafny", defaultDafny, "the pinned Dafny binary")
	flags.BoolVar(&opts.static, "static", false, "run only the rules that need no Dafny binary")
	flags.StringVar(&opts.lockPath, "lock", "", "a JSON object that maps each locked file to its canonical digest")
	flags.StringVar(&opts.approvedPath, "approved", "", "a JSON list of approved audit findings")
	flags.StringVar(&opts.goModuleName, "go-module-name", "", "the Go package path of the generated tree")
	flags.IntVar(&opts.resourceLimit, "resource-limit", defaultResourceLimit, "the Dafny resource limit per proof")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 1 || opts.resourceLimit <= 0 {
		return errUsage
	}
	opts.dir = flags.Arg(0)
	switch args[0] {
	case commandCheck:
		result, err := check(ctx, opts)
		if err != nil {
			return err
		}
		return report(out, opts.dir, result.problems)
	case commandDigest:
		return printDigests(out, opts.dir)
	default:
		return errUsage
	}
}

// check runs every rule on one dafny folder. A structure problem stops the check: the other
// rules need the roles of the modules.
func check(ctx context.Context, opts options) (checkResult, error) {
	c, problems, err := loadComponent(opts.dir)
	if err != nil || c.model == nil {
		return checkResult{problems: problems}, err
	}
	lock, approvals, err := readInputs(opts)
	if err != nil {
		return checkResult{}, err
	}
	problems = append(problems, c.staticProblems(lock)...)
	if opts.static {
		return checkResult{problems: problems}, nil
	}
	if c.impl != nil && opts.goModuleName == "" {
		return checkResult{}, fmt.Errorf("%s refines %s: pass -go-module-name", c.impl.name, c.contracts.name)
	}
	scratch, err := os.MkdirTemp("", scratchPrefix)
	if err != nil {
		return checkResult{}, fmt.Errorf("make the scratch folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	r := &runner{
		dafny: opts.dafny, resourceLimit: opts.resourceLimit, goModuleName: opts.goModuleName, scratch: scratch,
	}
	run, err := r.check(ctx, c, approvals)
	run.problems = append(problems, run.problems...)
	return run, err
}

func report(out io.Writer, dir string, problems []problem) error {
	for _, p := range problems {
		if _, err := fmt.Fprintln(out, p); err != nil {
			return fmt.Errorf("write the report: %w", err)
		}
	}
	if len(problems) > 0 {
		return errProblems
	}
	if _, err := fmt.Fprintf(out, "formalgate ok: %s\n", dir); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	return nil
}

// printDigests prints the lock of a dafny folder: the canonical digest of each locked file.
func printDigests(out io.Writer, dir string) error {
	c, problems, err := loadComponent(dir)
	if err != nil {
		return err
	}
	if c.model == nil {
		return report(out, dir, problems)
	}
	data, err := json.MarshalIndent(c.digests(), "", jsonIndent)
	if err != nil {
		return fmt.Errorf("encode the lock: %w", err)
	}
	_, err = fmt.Fprintln(out, string(data))
	return err
}

// readInputs reads the lock and the approved list. An empty path reads nothing, and without a lock
// the lock rule checks nothing. A lock of null holds no digest, so every locked file fails.
func readInputs(opts options) (lock map[string]string, approvals []approval, err error) {
	if opts.lockPath != "" {
		if readErr := readJSON(opts.lockPath, &lock); readErr != nil {
			return nil, nil, readErr
		}
		if lock == nil {
			lock = map[string]string{}
		}
	}
	if opts.approvedPath != "" {
		if approvals, err = readApprovals(opts.approvedPath); err != nil {
			return nil, nil, err
		}
	}
	return lock, approvals, nil
}

func readApprovals(path string) ([]approval, error) {
	var approvals []approval
	if err := readJSON(path, &approvals); err != nil {
		return nil, err
	}
	return approvals, nil
}

// readJSON decodes one JSON document and rejects unknown fields and trailing data.
func readJSON(path string, into any) error {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	if dec.More() {
		return fmt.Errorf("decode %s: trailing data", path)
	}
	return nil
}
