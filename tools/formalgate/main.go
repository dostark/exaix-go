// Command formalgate verifies and runs the pinned dafnygate third-party tool.
//
// Boundary: tool. It downloads and verifies pinned release assets in a cache,
// then forwards check, digest, corpus, and version commands to the verified
// binaries without building any inline plugin or gate implementation.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

const (
	commandVersion  = "version"
	commandCheck    = "check"
	commandDigest   = "digest"
	exitUsageCode   = 2
	commandCorpus   = "corpus"
	dafnyName       = "dafny"
	flagDafny       = "dafny"
	flagJSON        = "json"
	defaultDafny    = dafnyName
	profileFileName = "profile.json"
	lockFileName    = "lock.json"
	runnerModule    = "example.com/formal/internal/verified/runlifecycle"
)

var errUsage = errors.New("usage: formalgate version | formalgate check [-dafny path] [-lock file] " +
	"[-approved file] [-go-module-name name] [-resource-limit n] <dafny-folder> | " +
	"formalgate digest [-dafny path] <dafny-folder> | formalgate corpus [-dafny path] [-parallel n] [-json]")

type wrapper struct {
	root   string
	stdout io.Writer
	stderr io.Writer
	stdin  io.Reader
	client *http.Client
	rename func(string, string) error
}

type parsedCommand struct {
	name          string
	dafny         string
	lockPath      string
	approvedPath  string
	goModuleName  string
	resourceLimit int
	resourceSet   bool
	folder        string
	parallel      int
	parallelSet   bool
	jsonOutput    bool
}

func newWrapper(root string, stdout, stderr io.Writer) *wrapper {
	return &wrapper{
		root: root, stdout: stdout, stderr: stderr, stdin: os.Stdin,
		client: http.DefaultClient, rename: os.Rename,
	}
}

func main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

// Run runs the pinned formal gate wrapper and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	root, err := repoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "formalgate:", err)
		return 1
	}
	return newWrapper(root, stdout, stderr).run(context.Background(), args)
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		lockPath := filepath.Join(dir, lockDir, lockFileName)
		if _, statErr := os.Stat(lockPath); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("tools/formalgate/lock.json not found")
		}
		dir = parent
	}
}

func (w *wrapper) run(ctx context.Context, args []string) int {
	command, err := parseCommand(args)
	if err != nil {
		return w.fail(err)
	}
	lock, profile, err := w.loadConfig()
	if err != nil {
		return w.fail(err)
	}
	if profile.DafnyVersion != lock.DafnyVersion {
		return w.fail(fmt.Errorf("profile dafny_version %s differs from lock %s",
			profile.DafnyVersion, lock.DafnyVersion))
	}
	code, err := w.execute(ctx, command, lock, profile)
	if err != nil {
		return w.fail(err)
	}
	return code
}

func (w *wrapper) fail(err error) int {
	_, _ = fmt.Fprintln(w.stderr, "formalgate:", err)
	if errors.Is(err, errUsage) {
		return exitUsageCode
	}
	return 1
}

func (w *wrapper) loadConfig() (toolLock, gateProfile, error) {
	var lock toolLock
	var profile gateProfile
	lockData, err := os.ReadFile(filepath.Join(w.root, lockDir, lockFileName)) // #nosec G304 -- Fixed repository path.
	if err != nil {
		return lock, profile, fmt.Errorf("read lock.json: %w", err)
	}
	lock, err = decodeLock(lockData)
	if err != nil {
		return lock, profile, err
	}
	profileData, err := os.ReadFile( // #nosec G304 -- Fixed repository path.
		filepath.Join(w.root, lockDir, profileFileName))
	if err != nil {
		return lock, profile, fmt.Errorf("read profile.json: %w", err)
	}
	profile, err = decodeProfile(profileData)
	if err != nil {
		return lock, profile, err
	}
	return lock, profile, nil
}

func parseCommand(args []string) (parsedCommand, error) {
	if len(args) == 0 {
		return parsedCommand{}, errUsage
	}
	switch args[0] {
	case commandVersion:
		if len(args) != 1 {
			return parsedCommand{}, errUsage
		}
		return parsedCommand{name: commandVersion}, nil
	case commandCheck:
		return parseCheckDigest(args, true)
	case commandDigest:
		return parseCheckDigest(args, false)
	case commandCorpus:
		return parseCorpus(args)
	default:
		return parsedCommand{}, errUsage
	}
}

func parseCheckDigest(args []string, check bool) (parsedCommand, error) {
	name := args[0]
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	command := parsedCommand{name: name}
	flags.StringVar(&command.dafny, flagDafny, defaultDafny, "the pinned Dafny binary")
	if check {
		flags.StringVar(&command.lockPath, "lock", "", "a JSON object that maps locked files to digests")
		flags.StringVar(&command.approvedPath, "approved", "", "a JSON list of approved audit findings")
		flags.StringVar(&command.goModuleName, "go-module-name", "", "Go module path of generated tree")
		flags.IntVar(&command.resourceLimit, "resource-limit", 0, "Dafny resource limit per proof")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return command, fmt.Errorf("%w: %w", errUsage, err)
	}
	if flags.NArg() != 1 {
		return command, errUsage
	}
	command.folder = flags.Arg(0)
	visited := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if check && visited["resource-limit"] {
		if command.resourceLimit <= 0 {
			return command, errUsage
		}
		command.resourceSet = true
	}
	return command, nil
}

func parseCorpus(args []string) (parsedCommand, error) {
	flags := flag.NewFlagSet("corpus", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	command := parsedCommand{name: commandCorpus, parallel: 1}
	flags.StringVar(&command.dafny, flagDafny, defaultDafny, "the pinned Dafny binary")
	flags.IntVar(&command.parallel, "parallel", 1, "maximum concurrent cases")
	flags.BoolVar(&command.jsonOutput, flagJSON, false, "print the JSON summary schema")
	if err := flags.Parse(args[1:]); err != nil {
		return command, fmt.Errorf("%w: %w", errUsage, err)
	}
	if flags.NArg() != 0 {
		return command, errUsage
	}
	visited := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["parallel"] {
		if command.parallel <= 0 {
			return command, errUsage
		}
		command.parallelSet = true
	}
	return command, nil
}

func (w *wrapper) execute(ctx context.Context, command parsedCommand, lock toolLock,
	profile gateProfile,
) (int, error) {
	profilePath, err := filepath.Abs(filepath.Join(w.root, lockDir, profileFileName))
	if err != nil {
		return 0, err
	}
	switch command.name {
	case commandVersion:
		return w.versionCommand(ctx, lock)
	case commandCheck, commandDigest:
		return w.checkDigestCommand(ctx, command, lock, profilePath)
	case commandCorpus:
		return w.corpusCommand(ctx, command, lock, profile, profilePath)
	default:
		return 0, errUsage
	}
}

func strconvPositive(value int) (string, error) {
	if value <= 0 {
		return "", errUsage
	}
	return strconv.Itoa(value), nil
}
