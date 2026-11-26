package l1

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxProcessArgs is the largest argument vector a request may carry.
	MaxProcessArgs = 256
	// MaxProcessArgBytes is the largest single argument.
	MaxProcessArgBytes = 4096
	// MaxProcessArgvBytes is the largest combined argument vector.
	MaxProcessArgvBytes = 64 << 10
	// MaxProcessEnvKeys is the largest explicit environment.
	MaxProcessEnvKeys = 64
	// MaxProcessEnvValueBytes is the largest environment value.
	MaxProcessEnvValueBytes = 4096
	// MaxProcessOutputBytes is the largest kept output of one stream.
	MaxProcessOutputBytes = 1 << 20
	// MaxProcessTimeout is the longest accepted child timeout.
	MaxProcessTimeout = 10 * time.Minute

	processEnvKeyPattern = `^[A-Za-z_][A-Za-z0-9_]*$`

	// ProcessExitCategoryOK reports exit code zero.
	ProcessExitCategoryOK = "ok"
	// ProcessExitCategoryFailed reports a non-zero exit code.
	ProcessExitCategoryFailed = "failed"
	// ProcessExitCategoryCanceled reports a canceled caller.
	ProcessExitCategoryCanceled = "canceled"
	// ProcessExitCategoryTimedOut reports an expired caller deadline.
	ProcessExitCategoryTimedOut = "timed_out"

	processDefaultCwd = "."

	processFieldArgs        = "args"
	processFieldEnvironment = "environment"
)

var (
	// ErrUnknownExecutable reports an executable identity outside the approved set.
	ErrUnknownExecutable = errors.New("executable identity is not approved")
	// ErrNoProcessRecorder reports a missing recorder.
	ErrNoProcessRecorder = errors.New("no process recorder")
	processEnvKeyRegexp  = regexp.MustCompile(processEnvKeyPattern)
)

// ProcessEnvironment is one explicit child environment entry.
type ProcessEnvironment struct {
	Key   string
	Value string
}

// ProcessInput is the unvalidated request from a trusted operation.
type ProcessInput struct {
	Executable     string
	Args           []string
	Cwd            string
	Environment    []ProcessEnvironment
	MaxOutputBytes int
	Timeout        time.Duration
}

// ProcessRequest is the validated request for the trusted launch broker.
type ProcessRequest struct {
	Executable     string
	Args           []string
	Cwd            string
	Environment    []ProcessEnvironment
	MaxOutputBytes int
	Timeout        time.Duration
}

// ProcessPolicy names the executables that the trusted host approved.
type ProcessPolicy struct {
	Approved []string
}

// ProcessRequestError reports a rejected request with a bounded category.
type ProcessRequestError struct {
	Field    string
	Category string
}

// Error returns the field and the category and no authored value.
func (e *ProcessRequestError) Error() string {
	return "invalid process request: " + e.Field + " " + e.Category
}

// RawProcessOutput is the recorder result before bounding.
type RawProcessOutput struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// ProcessRecorder is the fake seam. The stage 4 broker implements it with a real launcher.
type ProcessRecorder interface {
	Run(ctx context.Context, request ProcessRequest) (RawProcessOutput, error)
}

// ProcessResult is the bounded projection of one recorded process.
type ProcessResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Category string
}

// BuildProcessRequest validates one input and returns the typed request.
// It resolves no executable and starts no process.
func BuildProcessRequest(policy ProcessPolicy, input ProcessInput) (ProcessRequest, error) {
	if !slices.Contains(policy.Approved, input.Executable) || input.Executable == "" {
		return ProcessRequest{}, ErrUnknownExecutable
	}
	args, err := validateProcessArgs(input.Args)
	if err != nil {
		return ProcessRequest{}, err
	}
	cwd, err := validateProcessCwd(input.Cwd)
	if err != nil {
		return ProcessRequest{}, err
	}
	environment, err := validateProcessEnvironment(input.Environment)
	if err != nil {
		return ProcessRequest{}, err
	}
	if input.MaxOutputBytes <= 0 || input.MaxOutputBytes > MaxProcessOutputBytes {
		return ProcessRequest{}, &ProcessRequestError{Field: "max_output_bytes", Category: "out_of_range"}
	}
	if input.Timeout <= 0 || input.Timeout > MaxProcessTimeout {
		return ProcessRequest{}, &ProcessRequestError{Field: "timeout", Category: "out_of_range"}
	}
	return ProcessRequest{
		Executable: input.Executable, Args: args, Cwd: cwd, Environment: environment,
		MaxOutputBytes: input.MaxOutputBytes, Timeout: input.Timeout,
	}, nil
}

func validateProcessArgs(args []string) ([]string, error) {
	if len(args) > MaxProcessArgs {
		return nil, &ProcessRequestError{Field: processFieldArgs, Category: "too_many"}
	}
	total := 0
	for _, arg := range args {
		if len(arg) > MaxProcessArgBytes || strings.ContainsRune(arg, 0) {
			return nil, &ProcessRequestError{Field: processFieldArgs, Category: "invalid_argument"}
		}
		total += len(arg)
	}
	if total > MaxProcessArgvBytes {
		return nil, &ProcessRequestError{Field: processFieldArgs, Category: "too_large"}
	}
	return slices.Clone(args), nil
}

func validateProcessCwd(cwd string) (string, error) {
	if cwd == "" {
		return processDefaultCwd, nil
	}
	if strings.ContainsAny(cwd, "\\\x00") || path.IsAbs(cwd) {
		return "", &ProcessRequestError{Field: "cwd", Category: "invalid_path"}
	}
	cleaned := path.Clean(cwd)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", &ProcessRequestError{Field: "cwd", Category: "invalid_path"}
	}
	return cleaned, nil
}

func validateProcessEnvironment(environment []ProcessEnvironment) ([]ProcessEnvironment, error) {
	if len(environment) > MaxProcessEnvKeys {
		return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "too_many"}
	}
	seen := make(map[string]struct{}, len(environment))
	out := make([]ProcessEnvironment, 0, len(environment))
	for _, entry := range environment {
		switch {
		case !processEnvKeyRegexp.MatchString(entry.Key):
			return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "invalid_key"}
		case IsInjectionEnvVar(entry.Key):
			return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "forbidden_key"}
		case IsSecretEnvVar(entry.Key):
			return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "forbidden_key"}
		case len(entry.Value) > MaxProcessEnvValueBytes || strings.ContainsRune(entry.Value, 0):
			return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "invalid_value"}
		}
		if _, found := seen[entry.Key]; found {
			return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "duplicate_key"}
		}
		seen[entry.Key] = struct{}{}
		out = append(out, entry)
	}
	return out, nil
}

// RunRecordedProcess builds one request, calls the recorder and projects bounded output.
// It starts no process itself.
func RunRecordedProcess(
	ctx context.Context, policy ProcessPolicy, input ProcessInput, recorder ProcessRecorder,
) (ProcessResult, error) {
	request, err := BuildProcessRequest(policy, input)
	if err != nil {
		return ProcessResult{}, err
	}
	if recorder == nil {
		return ProcessResult{}, ErrNoProcessRecorder
	}
	raw, err := recorder.Run(ctx, request)
	if err != nil {
		return ProcessResult{}, fmt.Errorf("record process: %w", err)
	}
	return ProcessResult{
		ExitCode: raw.ExitCode,
		Stdout:   boundedTail(raw.Stdout, request.MaxOutputBytes),
		Stderr:   boundedTail(raw.Stderr, request.MaxOutputBytes),
		Category: processCategory(ctx, raw.ExitCode),
	}, nil
}

func processCategory(ctx context.Context, exitCode int) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ProcessExitCategoryTimedOut
	case errors.Is(ctx.Err(), context.Canceled):
		return ProcessExitCategoryCanceled
	case exitCode == 0:
		return ProcessExitCategoryOK
	default:
		return ProcessExitCategoryFailed
	}
}

// boundedTail keeps the last limit bytes of value and never splits a UTF-8 scalar.
func boundedTail(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	start := len(value) - limit
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:]
}

const (
	allowedParentEnvSlots = 7

	// ProcessEnvInherit keeps the parent environment minus injection variables.
	ProcessEnvInherit = "inherit"
	// ProcessEnvAllowlist keeps only safe parent keys and explicit launch entries.
	ProcessEnvAllowlist = "allowlist"
)

// AllowedParentEnvKeys returns the parent variables that are safe for any child.
func AllowedParentEnvKeys() []string {
	return []string{"PATH", "HOME", "LANG", "LC_ALL", "TERM", "TMPDIR", "DENO_DIR"}
}

func injectionEnvKeys() []string {
	return []string{
		"BASH_ENV", "ENV", "NODE_OPTIONS", "NODE_PATH", "PYTHONPATH", "PYTHONSTARTUP",
		"RUBYOPT", "PERL5LIB", "GEM_HOME", "GEM_PATH", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS",
	}
}

func injectionEnvPrefixes() []string {
	return []string{"LD_", "DYLD_", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"}
}

func proxyEnvKeys() []string {
	return []string{
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "no_proxy",
	}
}

// SecretEnvPattern matches a variable name that implies a credential.
var SecretEnvPattern = regexp.MustCompile(`(?i)API_KEY|SECRET|PASSWORD|CREDENTIAL|PRIVATE_KEY`)

// ProcessTimeoutError reports an expired child timeout.
type ProcessTimeoutError struct {
	Timeout time.Duration
}

// Error returns the timeout and no command line.
func (e *ProcessTimeoutError) Error() string {
	return "process timed out after " + e.Timeout.String()
}

// IsInjectionEnvVar reports a variable that injects code or configuration into a child.
func IsInjectionEnvVar(key string) bool {
	for _, prefix := range injectionEnvPrefixes() {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return slices.Contains(injectionEnvKeys(), key)
}

// IsSecretEnvVar reports a variable whose name implies a credential.
func IsSecretEnvVar(key string) bool { return SecretEnvPattern.MatchString(key) }

// BuildChildEnvironment ports the pinned child environment policy.
// The inherit mode keeps the parent environment minus injection variables.
// The allowlist mode keeps only safe parent keys and explicit non-secret launch entries.
func BuildChildEnvironment(mode string, parent, launch map[string]string) (map[string]string, error) {
	switch mode {
	case ProcessEnvInherit:
		return inheritEnvironment(parent, launch), nil
	case ProcessEnvAllowlist:
		return allowlistEnvironment(parent, launch), nil
	default:
		return nil, &ProcessRequestError{Field: processFieldEnvironment, Category: "unknown_mode"}
	}
}

func inheritEnvironment(parent, launch map[string]string) map[string]string {
	out := make(map[string]string, len(parent)+len(launch))
	for key, value := range parent {
		if !IsInjectionEnvVar(key) {
			out[key] = value
		}
	}
	for key, value := range launch {
		if !IsInjectionEnvVar(key) {
			out[key] = value
		}
	}
	return out
}

func allowlistEnvironment(parent, launch map[string]string) map[string]string {
	out := make(map[string]string, allowedParentEnvSlots+len(launch))
	for _, key := range AllowedParentEnvKeys() {
		if value, found := parent[key]; found && !IsSecretEnvVar(key) {
			out[key] = value
		}
	}
	for key, value := range launch {
		if IsSecretEnvVar(key) || IsInjectionEnvVar(key) || slices.Contains(proxyEnvKeys(), key) {
			continue
		}
		out[key] = value
	}
	return out
}
