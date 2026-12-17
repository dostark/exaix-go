package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

// Execution bounds.
const (
	MaxStepOutputBytes = 4 << 20
	DefaultStepTimeout = 120 * time.Second
)

// Infrastructure reasons that a step reports.
const (
	InfraStepTimeout          = "step_timeout"
	InfraInterrupted          = "interrupted"
	InfraStepFieldUnsupported = "step_field_unsupported"
	InfraStepInvalid          = "step_invalid"
	InfraVariableUnset        = "variable_unset"
	InfraSandboxPathRejected  = ReasonSandboxPathRejected
	InfraStepStartFailed      = "step_start_failed"
	InfraOutputTooLarge       = "step_output_too_large"
	InfraJournalUnreadable    = "journal_unreadable"
)

// StepStatus is the execution status of one step before its criteria are evaluated.
type StepStatus string

// Step execution statuses.
const (
	StepStatusPassed                StepStatus = "passed"
	StepStatusFailed                StepStatus = "failed"
	StepStatusInfrastructureFailure StepStatus = "infrastructure_failure"
)

const (
	runtimeProgramName    = "exaix"
	controllerProgramName = "exactl"
	defaultRuntimeDir     = ".exa"
	journalFile           = "journal.db"
	stepRecord            = "scenario.step"
	daemonCommand         = "daemon"
	daemonStartAction     = "start"
	daemonStopAction      = "stop"
	requestCreateAction   = "create"
	journalMatched        = `[{"matched":1}]`
	journalNoMatch        = "[]"
	negativeAssertionText = "Negative assertion evaluated immediately"
	stepTypeWaitForFile   = "wait-for-file"
	stepTypeFileContains  = "file-contains"
	stepTypeJSONAssert    = "json-assert"
	stepTypeWriteFile     = "write-file"
	stepTypeRemoveFiles   = "remove-files"
	stepTypeJournalAssert = "journal-assert"
	kindFileNotExists     = "file-not-exists"
	kindTextContains      = "text-contains"
	kindTextMatches       = "text-matches"
	waitPollInterval      = 250 * time.Millisecond
	commandWaitDelay      = 5 * time.Second
	journalBusyMs         = 1000
	writeFileMode         = 0o600
	failedExitCode        = 1
	maxRequestOutputLines = 64
	stepFieldArgs         = "args"
	stepFieldCommand      = "command"
	supportedRegexpFlags  = "ims"
	stepFieldFilePattern  = "file_pattern"
	teardownRecord        = "scenario.teardown"
	teardownStopFailed    = "stop_failed"
	teardownStopTimeout   = "stop_timeout"
	teardownKilled        = "killed"
	teardownAlreadyGone   = "already_stopped"
	teardownKillFailed    = "kill_failed"
	teardownLimit         = 2 * time.Minute
	forcedStopLimit       = 10 * time.Second
	daemonStatusAction    = "status"
	daemonLockFile        = "daemon.lock"
	outputFlag            = "-o"
	logCommandWord        = "log"
	logWaitCommand        = "wait"
	logListCommand        = "list"
	logVerifyCommand      = "verify"
	dbFlag                = "--db"
)

// ErrExactlMissing reports a --bin whose directory holds no exactl program. The runner treats it as a usage error.
var ErrExactlMissing = errors.New("no exactl program beside --bin")

var requestCreatedLine = regexp.MustCompile(`^request\.created (.+) \(trace_id=([^,]+), outcome=[^)]*\)$`)

// errNoJournal reports a sandbox whose journal does not exist yet or holds no schema.
var errNoJournal = errors.New("the journal does not exist")

func knownVarNames() []string {
	return []string{
		varWorkspaceRoot, varRequestFixture, varCellProvider, varRepoRoot, varJournalBaseline, varStepBaseline,
		varRequestID,
	}
}

// StepObservation is what one step produced. The criterion evaluator reads it with the workspace files.
type StepObservation struct {
	StepID      string
	Type        string
	ExitCode    int
	Stdout      string
	Stderr      string
	InfraReason string
	Duration    time.Duration
}

// Status maps the observation to its execution status.
func (o StepObservation) Status() StepStatus {
	switch {
	case o.InfraReason != "":
		return StepStatusInfrastructureFailure
	case o.ExitCode == 0:
		return StepStatusPassed
	default:
		return StepStatusFailed
	}
}

func infraObservation(reason, format string, args ...any) StepObservation {
	return StepObservation{ExitCode: failedExitCode, InfraReason: reason, Stderr: fmt.Sprintf(format, args...)}
}

// StepExecutor runs the black-box steps of one scenario inside its sandbox.
type StepExecutor struct {
	sandbox         *Sandbox
	scenarioID      string
	logger          *slog.Logger
	vars            map[string]string
	traceID         string
	journalBaseline int64
}

// NewStepExecutor binds a sandbox to the exactl program beside bin and records the journal baseline.
func NewStepExecutor(
	ctx context.Context, sb *Sandbox, bin, scenarioID string, logger *slog.Logger,
) (*StepExecutor, error) {
	exactl := filepath.Join(filepath.Dir(bin), controllerProgramName)
	if !holdsExecutable(filepath.Dir(exactl), controllerProgramName) {
		return nil, fmt.Errorf("%w: %s", ErrExactlMissing, exactl)
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	sb.exactl = exactl
	executor := &StepExecutor{sandbox: sb, scenarioID: scenarioID, logger: logger, vars: sb.Vars()}
	head, err := executor.journalHead(ctx)
	if err != nil {
		return nil, err
	}
	executor.journalBaseline = head
	executor.vars[varJournalBaseline] = strconv.FormatInt(head, 10)
	return executor, nil
}

// Execute runs one step and records scenario.step. It never returns an error: a fault is an infrastructure reason.
func (e *StepExecutor) Execute(ctx context.Context, step ScenarioStep) StepObservation {
	started := time.Now()
	observation := e.run(ctx, step)
	observation.StepID, observation.Type, observation.Duration = step.ID, step.Type, time.Since(started)
	e.logger.Info(stepRecord, logScenarioID, e.scenarioID, "step_id", step.ID, "type", step.Type,
		"status", string(observation.Status()), "duration_ms", observation.Duration.Milliseconds())
	return observation
}

func (e *StepExecutor) run(ctx context.Context, step ScenarioStep) StepObservation {
	if field := unsupportedStepField(step); field != "" {
		return infraObservation(InfraStepFieldUnsupported, "%s steps do not support %s", step.Type, field)
	}
	head, err := e.journalHead(ctx)
	if err != nil {
		return infraObservation(InfraJournalUnreadable, "%v", err)
	}
	e.vars[varStepBaseline] = strconv.FormatInt(head, 10)
	timeout := DefaultStepTimeout
	if step.TimeoutSec > 0 {
		timeout = time.Duration(step.TimeoutSec) * time.Second
	}
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch step.Type {
	case StepExactl:
		return e.runExactl(stepCtx, step)
	case stepTypeWaitForFile:
		return e.waitForFile(stepCtx, step)
	case stepTypeFileContains:
		return e.fileContains(stepCtx, step)
	case stepTypeJSONAssert:
		return StepObservation{}
	case stepTypeWriteFile:
		return e.writeFile(step)
	case stepTypeRemoveFiles:
		return e.removeFiles(step)
	case stepTypeJournalAssert:
		return e.journalAssert(stepCtx, step)
	}
	return infraObservation(InfraStepFieldUnsupported, "the runner does not execute %s steps", step.Type)
}

func stepFields() map[string][]string {
	return map[string][]string{
		StepExactl:            {stepFieldCommand, stepFieldArgs, "env"},
		stepTypeWaitForFile:   {stepFieldArgs},
		stepTypeFileContains:  {stepFieldFilePattern, stepFieldArgs},
		stepTypeJSONAssert:    {stepFieldFilePattern},
		stepTypeWriteFile:     {"path", "content", "append"},
		stepTypeRemoveFiles:   {stepFieldArgs},
		stepTypeJournalAssert: {"action_type", "action_types", "trace_scoped", "latest_only", "project"},
	}
}

func commonStepFields() []string {
	return []string{
		fieldID, "type", "name", "cells", inputCriteriaField, outputCriteriaField, "continue_on_failure",
		"expect_failure", "step_weight", "step_pass_threshold", "timeout_sec",
	}
}

// unsupportedStepField names the first decoded key that the executor would ignore. A hand-built step has none.
func unsupportedStepField(step ScenarioStep) string {
	allowed := slices.Concat(commonStepFields(), stepFields()[step.Type])
	for _, key := range slices.Sorted(maps.Keys(step.Raw)) {
		if !slices.Contains(allowed, key) {
			return key
		}
	}
	return ""
}

// expand substitutes the scenario variables and refuses a known variable that has no value yet.
func (e *StepExecutor) expand(text string) (string, error) {
	expanded := ExpandVars(text, e.vars)
	for _, match := range varPattern.FindAllStringSubmatch(expanded, -1) {
		if slices.Contains(knownVarNames(), match[1]) {
			return "", fmt.Errorf("$%s has no value", match[1])
		}
	}
	return expanded, nil
}

func (e *StepExecutor) expandAll(values []string) ([]string, error) {
	expanded := make([]string, 0, len(values))
	for _, value := range values {
		text, err := e.expand(value)
		if err != nil {
			return nil, err
		}
		expanded = append(expanded, text)
	}
	return expanded, nil
}

// cappedBuffer keeps the first limit bytes and reports whether more arrived.
type cappedBuffer struct {
	buffer   bytes.Buffer
	limit    int
	overflow bool
}

func (c *cappedBuffer) Write(data []byte) (int, error) {
	kept := data
	if room := max(c.limit-c.buffer.Len(), 0); len(kept) > room {
		c.overflow = true
		kept = kept[:room]
	}
	c.buffer.Write(kept)
	return len(data), nil
}

func (e *StepExecutor) runExactl(ctx context.Context, step ScenarioStep) StepObservation {
	args, err := e.expandAll(slices.Concat(strings.Fields(step.Command), step.Args))
	if err != nil {
		return infraObservation(InfraVariableUnset, "%v", err)
	}
	env, err := e.stepEnv(step.Env)
	if err != nil {
		return infraObservation(InfraVariableUnset, "%v", err)
	}
	stdout := &cappedBuffer{limit: MaxStepOutputBytes}
	stderr := &cappedBuffer{limit: MaxStepOutputBytes}
	commandArgs := adaptExactlLogArgs(args, e.journalPath())
	// #nosec G204 -- The program is the exactl beside --bin, and the arguments go to it without a shell.
	command := exec.CommandContext(ctx, e.sandbox.exactl, commandArgs...)
	command.Dir, command.Env, command.Stdout, command.Stderr = e.sandbox.workspaceRoot, env, stdout, stderr
	command.WaitDelay = commandWaitDelay
	if isAction(args, daemonCommand, daemonStartAction) {
		e.sandbox.daemonStarted = true
	}
	runErr := command.Run()
	observation := StepObservation{Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String()}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return withInfra(observation, contextReason(ctx), "%v", ctx.Err())
	case errors.As(runErr, &exitErr):
		observation.ExitCode = exitErr.ExitCode()
	case runErr != nil:
		return withInfra(observation, InfraStepStartFailed, "%v", runErr)
	}
	if stdout.overflow || stderr.overflow {
		return withInfra(observation, InfraOutputTooLarge, "output exceeds %d bytes", MaxStepOutputBytes)
	}
	e.afterExactl(args, observation)
	return observation
}

// adaptExactlLogArgs supplies the sandbox journal path to a kept log command that omits --db.
func adaptExactlLogArgs(args []string, journalPath string) []string {
	if len(args) < 2 || args[0] != logCommandWord ||
		!slices.Contains([]string{logWaitCommand, logListCommand, logVerifyCommand}, args[1]) ||
		slices.ContainsFunc(args[2:], func(arg string) bool {
			return arg == dbFlag || strings.HasPrefix(arg, dbFlag+"=")
		}) {
		return args
	}
	return append(slices.Clone(args), dbFlag, journalPath)
}

func withInfra(observation StepObservation, reason, format string, args ...any) StepObservation {
	observation.ExitCode, observation.InfraReason = failedExitCode, reason
	observation.Stderr += fmt.Sprintf(format, args...)
	return observation
}

func contextReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return InfraStepTimeout
	}
	return InfraInterrupted
}

func isAction(args []string, command, action string) bool {
	return len(args) > 1 && args[0] == command && args[1] == action
}

// afterExactl records the request of a request create step and clears the daemon mark after a stop.
func (e *StepExecutor) afterExactl(args []string, observation StepObservation) {
	if observation.ExitCode != 0 {
		return
	}
	if isAction(args, daemonCommand, daemonStopAction) {
		e.sandbox.daemonStarted = false
	}
	if isAction(args, exactlRequestCommand, requestCreateAction) {
		if requestID, traceID, found := extractRequest(observation.Stdout); found {
			e.vars[varRequestID], e.traceID = requestID, traceID
		}
	}
}

// stepEnv overlays the expanded step environment on the sandbox environment and scrubs a replaced PATH again.
func (e *StepExecutor) stepEnv(overlay map[string]string) ([]string, error) {
	env := e.sandbox.Env()
	for _, key := range slices.Sorted(maps.Keys(overlay)) {
		value, err := e.expand(overlay[key])
		if err != nil {
			return nil, err
		}
		if key == envPath {
			value = withoutDeno(value)
		}
		env = slices.DeleteFunc(env, func(entry string) bool { return strings.HasPrefix(entry, key+"=") })
		env = append(env, key+"="+value)
	}
	return env, nil
}

type requestCreated struct {
	RequestID string `json:"request_id"`
	TraceID   string `json:"trace_id"`
}

// extractRequest reads the request ID and trace from request create output in its JSON or text form.
func extractRequest(output string) (requestID, traceID string, found bool) {
	lines := 0
	for line := range strings.Lines(output) {
		lines++
		if lines > maxRequestOutputLines {
			break
		}
		line = strings.TrimSpace(line)
		var created requestCreated
		if json.Unmarshal([]byte(line), &created) == nil && created.RequestID != "" {
			return created.RequestID, created.TraceID, true
		}
		if match := requestCreatedLine.FindStringSubmatch(line); match != nil {
			return strings.TrimSuffix(path.Base(filepath.ToSlash(match[1])), ".md"), match[2], true
		}
	}
	return "", "", false
}

// globPattern compiles a workspace-relative glob. It refuses an absolute or ".." glob and bracket or brace syntax.
func globPattern(glob string) (*regexp.Regexp, error) {
	if glob == "" || !filepath.IsLocal(filepath.FromSlash(glob)) {
		return nil, &InfrastructureError{Reason: InfraSandboxPathRejected, Err: fmt.Errorf("glob %q", glob)}
	}
	if strings.ContainsAny(glob, "[]{}") {
		err := fmt.Errorf("glob %q uses unsupported syntax", glob)
		return nil, &InfrastructureError{Reason: InfraStepInvalid, Err: err}
	}
	var pattern strings.Builder
	pattern.WriteString("^")
	for index := 0; index < len(glob); index++ {
		switch {
		case strings.HasPrefix(glob[index:], "**/"):
			pattern.WriteString("(?:.*/)?")
			index += len("**/") - 1
		case strings.HasPrefix(glob[index:], "**"):
			pattern.WriteString(".*")
			index++
		case glob[index] == '*':
			pattern.WriteString("[^/]*")
		case glob[index] == '?':
			pattern.WriteString("[^/]")
		default:
			pattern.WriteString(regexp.QuoteMeta(glob[index : index+1]))
		}
	}
	pattern.WriteString("$")
	return regexp.MustCompile(pattern.String()), nil
}

func observationForError(err error) StepObservation {
	if infra, ok := errors.AsType[*InfrastructureError](err); ok {
		return infraObservation(infra.Reason, "%v", infra.Err)
	}
	return infraObservation(InfraStepInvalid, "%v", err)
}

// findFiles returns the sorted workspace-relative regular files whose path, or with byBaseName also whose base
// name, matches a pattern. It does not descend into dot directories or follow symlinks. An unreadable
// workspace path is an error.
func (e *StepExecutor) findFiles(patterns []*regexp.Regexp, byBaseName bool) ([]string, error) {
	root, err := os.OpenRoot(e.sandbox.workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var matches []string
	walkErr := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && name != "." && strings.HasPrefix(entry.Name(), "."):
			return fs.SkipDir
		case !entry.Type().IsRegular():
			return nil
		}
		if slices.ContainsFunc(patterns, func(re *regexp.Regexp) bool {
			return re.MatchString(name) || (byBaseName && re.MatchString(entry.Name()))
		}) {
			matches = append(matches, name)
		}
		return nil
	})
	return matches, walkErr
}

func (e *StepExecutor) patterns(globs []string) ([]*regexp.Regexp, error) {
	patterns := make([]*regexp.Regexp, 0, len(globs))
	for _, glob := range globs {
		expanded, err := e.expand(glob)
		if err != nil {
			return nil, &InfrastructureError{Reason: InfraVariableUnset, Err: err}
		}
		pattern, err := globPattern(expanded)
		if err != nil {
			return nil, err
		}
		patterns = append(patterns, pattern)
	}
	return patterns, nil
}

// poll runs ready until it reports true, fails or ctx ends, pausing waitPollInterval between attempts.
func poll(ctx context.Context, ready func() (bool, error)) (bool, error) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, nil
		case <-timer.C:
		}
		if done, err := ready(); done || err != nil {
			return done, err
		}
		timer.Reset(waitPollInterval)
	}
}

func (e *StepExecutor) waitForFile(ctx context.Context, step ScenarioStep) StepObservation {
	if len(step.Args) == 0 {
		return infraObservation(InfraStepInvalid, "wait-for-file needs a glob argument")
	}
	patterns, err := e.patterns(step.Args[:1])
	if err != nil {
		return observationForError(err)
	}
	var matches []string
	found, err := poll(ctx, func() (bool, error) {
		var findErr error
		matches, findErr = e.findFiles(patterns, true)
		return len(matches) > 0, findErr
	})
	switch {
	case err != nil:
		return infraObservation(InfraStepInvalid, "%v", err)
	case !found:
		return infraObservation(contextReason(ctx), "no file matches %s", step.Args[0])
	}
	return StepObservation{Stdout: "File found: " + matches[0]}
}

// contentExpectation holds the text that the step's positive text criteria require in the newest match.
type contentExpectation struct {
	contains []string
	matches  []*regexp.Regexp
}

func expectationOf(criteria []Criterion) (contentExpectation, error) {
	var expectation contentExpectation
	for _, criterion := range criteria {
		switch criterion.Kind {
		case kindTextContains:
			expectation.contains = append(expectation.contains, rawStrings(criterion.Contains)...)
		case kindTextMatches:
			for _, text := range criterion.Matches {
				pattern, err := compileFlagged(text, criterion.Flags)
				if err != nil {
					return contentExpectation{}, err
				}
				expectation.matches = append(expectation.matches, pattern)
			}
		}
	}
	return expectation, nil
}

// rawStrings decodes a string or a list of strings.
func rawStrings(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	return nil
}

func compileFlagged(text, flags string) (*regexp.Regexp, error) {
	for _, flag := range flags {
		if !strings.ContainsRune(supportedRegexpFlags, flag) {
			return nil, fmt.Errorf("regular expression flag %q is not supported", flag)
		}
	}
	if flags != "" {
		text = "(?" + flags + ")" + text
	}
	return regexp.Compile(text)
}

func (e *StepExecutor) readCapped(name string) string {
	root, err := os.OpenRoot(e.sandbox.workspaceRoot)
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()
	file, err := root.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	data, _ := io.ReadAll(io.LimitReader(file, MaxStepOutputBytes))
	return string(data)
}

// newest returns the match with the latest modification time; a tie keeps the later name.
func (e *StepExecutor) newest(matches []string) string {
	best, bestTime := "", time.Time{}
	for _, name := range matches {
		info, err := os.Lstat(filepath.Join(e.sandbox.workspaceRoot, filepath.FromSlash(name)))
		if err == nil && !info.ModTime().Before(bestTime) {
			best, bestTime = name, info.ModTime()
		}
	}
	return best
}

func (e *StepExecutor) satisfies(matches []string, expectation contentExpectation) bool {
	if len(matches) == 0 {
		return false
	}
	if len(expectation.contains) == 0 && len(expectation.matches) == 0 {
		return true
	}
	content := e.readCapped(e.newest(matches))
	for _, text := range expectation.contains {
		if !strings.Contains(content, text) {
			return false
		}
	}
	return !slices.ContainsFunc(expectation.matches, func(re *regexp.Regexp) bool { return !re.MatchString(content) })
}

func (e *StepExecutor) fileContains(ctx context.Context, step ScenarioStep) StepObservation {
	globs := slices.DeleteFunc(slices.Concat([]string{step.FilePattern}, step.Args), func(glob string) bool {
		return glob == ""
	})
	patterns, err := e.patterns(globs)
	if err != nil {
		return observationForError(err)
	}
	if slices.ContainsFunc(step.OutputCriteria, func(c Criterion) bool { return c.Kind == kindFileNotExists }) {
		return StepObservation{Stdout: negativeAssertionText}
	}
	expectation, err := expectationOf(step.OutputCriteria)
	if err != nil {
		return infraObservation(InfraStepInvalid, "%v", err)
	}
	var matches []string
	found, err := poll(ctx, func() (bool, error) {
		var findErr error
		matches, findErr = e.findFiles(patterns, true)
		return e.satisfies(matches, expectation), findErr
	})
	if err != nil {
		return infraObservation(InfraStepInvalid, "%v", err)
	}
	if !found {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return StepObservation{ExitCode: failedExitCode, Stderr: "no file with the expected content matches " +
				strings.Join(globs, " or ")}
		}
		return infraObservation(InfraInterrupted, "%v", ctx.Err())
	}
	return StepObservation{Stdout: "File(s) ready: " + strings.Join(matches, ", ")}
}

// confinedName checks that name is a local path in root whose existing components are not symlinks.
func confinedName(root *os.Root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if name == "" || !filepath.IsLocal(clean) {
		err := fmt.Errorf("%q leaves the sandbox", name)
		return "", &InfrastructureError{Reason: InfraSandboxPathRejected, Err: err}
	}
	prefix := ""
	for segment := range strings.SplitSeq(clean, string(filepath.Separator)) {
		prefix = filepath.Join(prefix, segment)
		info, err := root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", &InfrastructureError{Reason: InfraStepInvalid, Err: err}
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			err := fmt.Errorf("%s is a symlink", prefix)
			return "", &InfrastructureError{Reason: InfraSandboxPathRejected, Err: err}
		}
	}
	return clean, nil
}

func (e *StepExecutor) writeFile(step ScenarioStep) StepObservation {
	name, content := step.Path, ""
	if name == "" && len(step.Args) > 0 {
		name = step.Args[0]
	}
	switch {
	case step.Content != nil:
		content = *step.Content
	case len(step.Args) > 1:
		content = step.Args[1]
	}
	expanded, err := e.expandAll([]string{name, content})
	if err != nil {
		return infraObservation(InfraVariableUnset, "%v", err)
	}
	if err = e.writeConfined(expanded[0], expanded[1], step.Append); err != nil {
		return observationForError(err)
	}
	return StepObservation{Stdout: "wrote " + expanded[0]}
}

func (e *StepExecutor) writeConfined(name, content string, appendText bool) error {
	root, err := os.OpenRoot(e.sandbox.workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	clean, err := confinedName(root, name)
	if err != nil {
		return err
	}
	if mkdirErr := root.MkdirAll(filepath.Dir(clean), sandboxDirMode); mkdirErr != nil {
		return mkdirErr
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if appendText {
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	file, err := root.OpenFile(clean, flags, writeFileMode)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(content)
	return errors.Join(writeErr, file.Close())
}

func (e *StepExecutor) removeFiles(step ScenarioStep) StepObservation {
	patterns, err := e.patterns(step.Args)
	if err != nil {
		return observationForError(err)
	}
	root, err := os.OpenRoot(e.sandbox.workspaceRoot)
	if err != nil {
		return infraObservation(InfraStepInvalid, "%v", err)
	}
	defer func() { _ = root.Close() }()
	matches, err := e.findFiles(patterns, true)
	if err != nil {
		return infraObservation(InfraStepInvalid, "%v", err)
	}
	removed := 0
	for _, name := range matches {
		if err = root.Remove(name); err != nil {
			return StepObservation{ExitCode: failedExitCode, Stderr: err.Error()}
		}
		removed++
	}
	return StepObservation{Stdout: fmt.Sprintf("removed %d file(s)", removed)}
}

func (e *StepExecutor) journalPath() string {
	return filepath.Join(e.sandbox.workspaceRoot, e.sandbox.runtimeDir, journalFile)
}

// openJournal opens the sandbox journal read-only. A missing or empty journal returns errNoJournal.
func (e *StepExecutor) openJournal(ctx context.Context) (*journalstore.QueryStore, error) {
	if _, err := os.Lstat(e.journalPath()); errors.Is(err, fs.ErrNotExist) {
		return nil, errNoJournal
	}
	store, err := journalstore.OpenQuery(ctx, e.journalPath(), journalstore.QueryOptions{
		BusyTimeoutMs: journalBusyMs, AllowEmpty: true,
	})
	if errors.Is(err, journalstore.ErrEmpty) {
		return nil, errNoJournal
	}
	return store, err
}

func (e *StepExecutor) journalHead(ctx context.Context) (int64, error) {
	store, err := e.openJournal(ctx)
	if errors.Is(err, errNoJournal) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = store.Close() }()
	return store.HeadSequence(ctx)
}

func (e *StepExecutor) journalAssert(ctx context.Context, step ScenarioStep) StepObservation {
	actions := step.ActionTypes
	if step.ActionType != "" {
		actions = append([]string{step.ActionType}, actions...)
	}
	if len(actions) == 0 || len(actions) > journalstore.MaxWaitEvents {
		return infraObservation(InfraStepInvalid, "journal-assert needs 1 to %d action types",
			journalstore.MaxWaitEvents)
	}
	if len(step.Project) > 0 {
		return e.projectedJournalAssert(ctx, step, actions)
	}
	query := journalstore.EventQuery{Actions: actions, SinceRowID: &e.journalBaseline}
	if step.TraceScoped {
		if e.traceID == "" {
			return infraObservation(InfraVariableUnset, "no request trace is known")
		}
		query.TraceID = e.traceID
	}
	store, err := e.openJournal(ctx)
	if errors.Is(err, errNoJournal) {
		return StepObservation{ExitCode: failedExitCode, Stdout: journalNoMatch, Stderr: err.Error()}
	}
	if err != nil {
		return infraObservation(InfraJournalUnreadable, "%v", err)
	}
	defer func() { _ = store.Close() }()
	_, found, err := store.FirstEvent(ctx, query)
	switch {
	case err != nil:
		return infraObservation(InfraJournalUnreadable, "%v", err)
	case found:
		return StepObservation{Stdout: journalMatched}
	}
	return StepObservation{ExitCode: failedExitCode, Stdout: journalNoMatch, Stderr: "no matching journal event"}
}

func (e *StepExecutor) projectedJournalAssert(
	ctx context.Context, step ScenarioStep, actions []string,
) StepObservation {
	trace := ""
	if step.TraceScoped {
		if e.traceID == "" {
			return infraObservation(InfraVariableUnset, "no request trace is known")
		}
		trace = e.traceID
	}
	events := make([]journalEvent, 0)
	for _, action := range actions {
		rows, err := e.journalEvents(ctx, Criterion{EventType: action}, trace)
		if errors.Is(err, errNoJournal) {
			return StepObservation{ExitCode: failedExitCode, Stdout: journalNoMatch, Stderr: err.Error()}
		}
		if err != nil {
			return infraObservation(InfraJournalUnreadable, "%v", err)
		}
		events = append(events, rows...)
	}
	if len(events) == 0 {
		return StepObservation{ExitCode: failedExitCode, Stdout: journalNoMatch, Stderr: "no matching journal event"}
	}
	if step.LatestOnly {
		events = events[:1]
	}
	projected := make([]map[string]any, 0, len(events))
	for _, event := range events {
		projected = append(projected, projectJournalEvent(event, step.Project))
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		return infraObservation(InfraCriterionUnreadable, "%v", err)
	}
	return StepObservation{Stdout: string(encoded)}
}

func projectJournalEvent(event journalEvent, fields map[string]string) map[string]any {
	payload := event.Payload
	if text, ok := payload.(string); ok {
		var decoded any
		if json.Unmarshal([]byte(text), &decoded) == nil {
			payload = decoded
		}
	}
	root := map[string]any{
		"action_type": event.ActionType, "trace_id": event.TraceID, "payload": payload,
	}
	row := make(map[string]any, len(fields))
	for alias, field := range fields {
		if value, ok := readJSONPath(root, jsonPathRoot+"."+field); ok {
			row[alias] = value
		}
	}
	return row
}

// Cleanup stops a daemon that a step started, then removes the sandbox. It runs after cancellation too.
// A failed stop kills the daemon, keeps the sandbox for diagnosis and returns the error.
func (sb *Sandbox) Cleanup(ctx context.Context) error {
	if sb.daemonStarted {
		if err := sb.stopDaemon(context.WithoutCancel(ctx)); err != nil {
			return err
		}
		sb.daemonStarted = false
	}
	if err := os.RemoveAll(sb.rootDir); err != nil {
		return fmt.Errorf("remove sandbox: %w", err)
	}
	return nil
}

// stopDaemon runs exactl daemon stop. When the stop fails or its limit expires, it kills the daemon whose PID
// exactl daemon status reported and writes one scenario.teardown Warn record.
func (sb *Sandbox) stopDaemon(base context.Context) error {
	ctx, cancel := context.WithTimeout(base, teardownLimit)
	defer cancel()
	pid := sb.daemonPID(ctx)
	output := &cappedBuffer{limit: MaxStepOutputBytes}
	stopErr := sb.control(ctx, output, daemonCommand, daemonStopAction).Run()
	if stopErr == nil {
		return nil
	}
	reason := teardownStopFailed
	if ctx.Err() != nil {
		reason = teardownStopTimeout
	}
	killCtx, cancelKill := context.WithTimeout(base, forcedStopLimit)
	defer cancelKill()
	outcome, killErr := sb.forceStop(killCtx, pid)
	logger := sb.logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	logger.Warn(teardownRecord, logScenarioID, sb.scenarioID, "pid", pid, logReason, reason, "outcome", outcome)
	return errors.Join(fmt.Errorf("daemon stop: %w: %s", stopErr, output.buffer.String()), killErr)
}

// daemonPID asks exactl daemon status for the PID of the running daemon. It returns 0 when none answers.
func (sb *Sandbox) daemonPID(ctx context.Context) int {
	output := &cappedBuffer{limit: MaxStepOutputBytes}
	status := sb.control(ctx, output, daemonCommand, daemonStatusAction, outputFlag, formatJSON)
	status.Stderr = io.Discard
	var snap daemon.StatusSnapshot
	if status.Run() != nil || output.overflow || json.Unmarshal(output.buffer.Bytes(), &snap) != nil ||
		snap.Status != daemon.WireStatusRunning || snap.PID == nil {
		return 0
	}
	return *snap.PID
}

// control returns an exactl command in the sandbox workspace with both outputs sent to output.
func (sb *Sandbox) control(ctx context.Context, output io.Writer, args ...string) *exec.Cmd {
	// #nosec G204 -- The program is the exactl beside --bin, and the arguments are constants.
	command := exec.CommandContext(ctx, sb.exactl, args...)
	command.Dir, command.Env, command.Stdout, command.Stderr = sb.workspaceRoot, sb.env, output, output
	command.WaitDelay = commandWaitDelay
	return command
}

// lockFree reports whether no process holds daemon.lock in the sandbox runtime directory.
func (sb *Sandbox) lockFree() (bool, error) {
	root, err := os.OpenRoot(sb.workspaceRoot)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	lock, err := root.Open(path.Join(filepath.ToSlash(sb.runtimeDir), daemonLockFile))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Close() }()
	return lockUnheld(lock)
}
