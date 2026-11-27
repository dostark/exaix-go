package l1_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

type recordingProcessRecorder struct {
	calls    int
	requests []l1.ProcessRequest
	raw      l1.RawProcessOutput
	err      error
}

func (r *recordingProcessRecorder) Run(_ context.Context, request l1.ProcessRequest) (l1.RawProcessOutput, error) {
	r.calls++
	r.requests = append(r.requests, request)
	return r.raw, r.err
}

type processFixture struct {
	ID          string   `json:"id"`
	Executable  string   `json:"executable"`
	Args        []string `json:"args"`
	Cwd         string   `json:"cwd"`
	Environment []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"environment"`
	MaxOutputBytes int `json:"maxOutputBytes"`
	TimeoutMs      int `json:"timeoutMs"`
}

type processObservation struct {
	ID              string   `json:"id"`
	Argv            []string `json:"argv"`
	Cwd             string   `json:"cwd"`
	EnvironmentKeys []string `json:"environment_keys"`
	Stdout          string   `json:"stdout"`
	Stderr          string   `json:"stderr"`
	ExitCode        int      `json:"exit_code"`
	Category        string   `json:"category"`
}

func loadProcessFixture(t *testing.T) (processFixture, processObservation) {
	t.Helper()
	input, observed, err := readCaseFiles(filepath.Join(referenceDir, processCaseID), processCaseID)
	if err != nil {
		t.Fatal(err)
	}
	var spec processFixture
	var observation processObservation
	if err := decodeStrict(input, &spec); err != nil {
		t.Fatal(err)
	}
	if err := decodeStrict(observed, &observation); err != nil {
		t.Fatal(err)
	}
	return spec, observation
}

func processInputOf(spec processFixture) l1.ProcessInput {
	environment := make([]l1.ProcessEnvironment, len(spec.Environment))
	for index, entry := range spec.Environment {
		environment[index] = l1.ProcessEnvironment{Key: entry.Key, Value: entry.Value}
	}
	return l1.ProcessInput{
		Executable: spec.Executable, Args: spec.Args, Cwd: spec.Cwd, Environment: environment,
		MaxOutputBytes: spec.MaxOutputBytes, Timeout: time.Duration(spec.TimeoutMs) * time.Millisecond,
	}
}

func TestSubprocessRequestAndOutputMatchReference(t *testing.T) {
	spec, observation := loadProcessFixture(t)
	policy := l1.ProcessPolicy{Approved: []string{spec.Executable}}
	input := processInputOf(spec)
	recorder := &recordingProcessRecorder{raw: l1.RawProcessOutput{
		ExitCode: observation.ExitCode, Stdout: observation.Stdout, Stderr: observation.Stderr,
	}}
	result, err := l1.RunRecordedProcess(t.Context(), policy, input, recorder)
	if err != nil {
		t.Fatal(err)
	}
	if recorder.calls != 1 {
		t.Fatalf("got %d recorder calls, want one", recorder.calls)
	}
	var request l1.ProcessRequest
	request, err = l1.BuildProcessRequest(policy, input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(recorder.requests[0], request) {
		t.Errorf("recorder got %+v, want the built request %+v", recorder.requests[0], request)
	}
	if !reflect.DeepEqual(request.Args, observation.Argv) || request.Cwd != observation.Cwd {
		t.Errorf("request %+v differs from the observation", request)
	}
	if len(request.Environment) != 1 || request.Environment[0].Key != observation.EnvironmentKeys[0] {
		t.Errorf("environment %+v differs from the observation keys", request.Environment)
	}
	if result.ExitCode != observation.ExitCode || result.Category != observation.Category {
		t.Errorf("got %+v, want exit %d category %q", result, observation.ExitCode, observation.Category)
	}
	if result.Stdout != observation.Stdout || result.Stderr != observation.Stderr {
		t.Errorf("got %q/%q, want the bounded observation", result.Stdout, result.Stderr)
	}
}

func TestSubprocessRequestRejectsInvalidInputBeforeRecording(t *testing.T) {
	spec, _ := loadProcessFixture(t)
	policy := l1.ProcessPolicy{Approved: []string{spec.Executable}}
	base := processInputOf(spec)
	mutations := map[string]func(*l1.ProcessInput){
		"unknown executable": func(in *l1.ProcessInput) { in.Executable = "other" },
		"absolute cwd":       func(in *l1.ProcessInput) { in.Cwd = "/tmp/escape" },
		"parent cwd":         func(in *l1.ProcessInput) { in.Cwd = "../escape" },
		"backslash cwd":      func(in *l1.ProcessInput) { in.Cwd = `work\..` },
		"nul argument":       func(in *l1.ProcessInput) { in.Args[0] = "a\x00b" },
		"injection key":      func(in *l1.ProcessInput) { in.Environment[0].Key = "LD_PRELOAD" },
		"secret key":         func(in *l1.ProcessInput) { in.Environment[0].Key = "API_KEY" },
		"duplicate key": func(in *l1.ProcessInput) {
			in.Environment = append(in.Environment, in.Environment[0])
		},
		"zero output limit":    func(in *l1.ProcessInput) { in.MaxOutputBytes = 0 },
		"zero timeout":         func(in *l1.ProcessInput) { in.Timeout = 0 },
		"timeout over maximum": func(in *l1.ProcessInput) { in.Timeout = l1.MaxProcessTimeout + time.Second },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			input := base
			input.Args = append([]string{}, base.Args...)
			input.Environment = append([]l1.ProcessEnvironment{}, base.Environment...)
			mutate(&input)
			recorder := &recordingProcessRecorder{}
			_, err := l1.RunRecordedProcess(t.Context(), policy, input, recorder)
			if err == nil {
				t.Fatal("an invalid request was accepted")
			}
			if name == "zero timeout" {
				rejected, ok := errors.AsType[*l1.ProcessRequestError](err)
				if !ok || rejected.Field != "timeout" {
					t.Errorf("error = %v, want the typed timeout validation error", err)
				}
			}
			if recorder.calls != 0 {
				t.Errorf("the recorder ran %d times for an invalid request", recorder.calls)
			}
		})
	}
}

func TestBuildChildEnvironmentMatchesThePinnedPolicy(t *testing.T) {
	parent := map[string]string{
		"PATH": "/bin", "LD_PRELOAD": "evil.so", "API_KEY": "secret",
		"HTTP_PROXY": "http://proxy", "EXA_FIXTURE": "parent",
	}
	launch := map[string]string{
		"EXA_FIXTURE": "on", "NODE_OPTIONS": "--require", "HTTP_PROXY": "http://proxy",
		"API_KEY": "secret",
	}
	inherited, err := l1.BuildChildEnvironment(l1.ProcessEnvInherit, parent, launch)
	if err != nil {
		t.Fatal(err)
	}
	wantInherited := map[string]string{
		"PATH": "/bin", "API_KEY": "secret", "HTTP_PROXY": "http://proxy", "EXA_FIXTURE": "on",
	}
	if !reflect.DeepEqual(inherited, wantInherited) {
		t.Errorf("got %v, want %v", inherited, wantInherited)
	}
	allowed, err := l1.BuildChildEnvironment(l1.ProcessEnvAllowlist, parent, launch)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(allowed, map[string]string{"PATH": "/bin", "EXA_FIXTURE": "on"}) {
		t.Errorf("got %v, want the safe allowlist", allowed)
	}
	if _, err := l1.BuildChildEnvironment("other", parent, launch); err == nil {
		t.Error("an unknown environment mode was accepted")
	}
}

func TestProcessEnvironmentClassification(t *testing.T) {
	allowed := l1.AllowedParentEnvKeys()
	if !slices.Contains(allowed, "PATH") || slices.Contains(allowed, "API_KEY") {
		t.Errorf("parent allowlist = %v, want PATH and no credential key", allowed)
	}
	injectionKeys := []string{
		"LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "BASH_ENV", "NODE_OPTIONS",
		"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_KEY_0",
	}
	for _, key := range injectionKeys {
		if !l1.IsInjectionEnvVar(key) {
			t.Errorf("%s is not classified as injection", key)
		}
	}
	for _, key := range []string{"PATH", "EXA_FIXTURE", "GIT_CONFIG_PARAMETERS_OK"} {
		if l1.IsInjectionEnvVar(key) {
			t.Errorf("%s is classified as injection", key)
		}
	}
	for _, key := range []string{"API_KEY", "MY_SECRET", "database_password", "GITHUB_CREDENTIAL"} {
		if !l1.IsSecretEnvVar(key) || !l1.SecretEnvPattern.MatchString(key) {
			t.Errorf("%s is not classified as secret", key)
		}
	}
	if l1.IsSecretEnvVar("PATH") {
		t.Error("PATH is classified as secret")
	}
}

func TestRecordedProcessPreservesTypedTimeout(t *testing.T) {
	spec, _ := loadProcessFixture(t)
	input := processInputOf(spec)
	policy := l1.ProcessPolicy{Approved: []string{spec.Executable}}
	recorder := &recordingProcessRecorder{err: &l1.ProcessTimeoutError{Timeout: input.Timeout}}
	_, err := l1.RunRecordedProcess(t.Context(), policy, input, recorder)
	timedOut, ok := errors.AsType[*l1.ProcessTimeoutError](err)
	if !ok || timedOut.Timeout != input.Timeout || recorder.calls != 1 {
		t.Errorf("error = %v, calls = %d; want the recorder's typed timeout", err, recorder.calls)
	}
}

func TestRunRecordedProcessProjectsExitAndContext(t *testing.T) {
	spec, _ := loadProcessFixture(t)
	policy := l1.ProcessPolicy{Approved: []string{spec.Executable}}
	input := processInputOf(spec)
	recorder := &recordingProcessRecorder{raw: l1.RawProcessOutput{ExitCode: 0, Stdout: "ok", Stderr: ""}}
	result, err := l1.RunRecordedProcess(t.Context(), policy, input, recorder)
	if err != nil {
		t.Fatal(err)
	}
	if result.Category != l1.ProcessExitCategoryOK {
		t.Errorf("category %q, want ok", result.Category)
	}
	if _, err := l1.RunRecordedProcess(t.Context(), policy, input, nil); !errors.Is(err, l1.ErrNoProcessRecorder) {
		t.Errorf("got %v, want the missing recorder error", err)
	}
}
