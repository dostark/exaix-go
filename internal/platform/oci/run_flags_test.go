package oci

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
)

const testRunImage = "docker.io/library/alpine@sha256:" +
	"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func validRunFlagSpec() attempt.AttemptSpec {
	return attempt.AttemptSpec{
		AttemptID:    "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d",
		ImageDigest:  testRunImage,
		Command:      []string{"/bin/true"},
		PIDsLimit:    64,
		MemoryLimit:  "256m",
		CPUsLimit:    "1.0",
		NofileLimit:  "256:256",
		ScratchLimit: "64m",
		Timeout:      attempt.DefaultAttemptTimeout,
	}
}

func buildRunArgsForTest(spec attempt.AttemptSpec, backend attempt.BackendKind) ([]string, error) {
	if err := attempt.ValidateAttemptSpec(spec); err != nil {
		return nil, err
	}
	args := runFlags(spec, backend, true)
	args = append(args, spec.ImageDigest)
	return append(args, spec.Command...), nil
}

func TestRunFlagsEnforceSEC04(t *testing.T) {
	t.Parallel()
	args, err := buildRunArgsForTest(validRunFlagSpec(), attempt.BackendPodman)
	if err != nil {
		t.Fatalf("buildRunArgsForTest: %v", err)
	}
	required := []string{
		"run", "--pull=never", "--rm=false", "--init", "--ipc=none",
		"--read-only", podmanNoReadOnlyTmpfs, "--cap-drop=ALL", "--security-opt=no-new-privileges:true",
		"--network=none", "--user", attempt.AttemptContainerUser,
		"--pids-limit=64", "--memory=256m", "--memory-swap=256m", "--cpus=1.0",
		"--ulimit", "nofile=256:256",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev,size=64m",
		"--workdir", "/tmp",
		"--env", "PATH=/usr/bin:/bin", "--env", "HOME=/tmp",
		testRunImage,
	}
	for _, flag := range required {
		if !slices.Contains(args, flag) {
			t.Errorf("missing required flag %q in %v", flag, args)
		}
	}
	for _, arg := range args {
		if arg == "-v" || strings.HasPrefix(arg, "--volume") || strings.HasPrefix(arg, "--mount") || arg == "-e" {
			t.Errorf("forbidden mount or passthrough env flag %q in %v", arg, args)
		}
	}
}

func TestRunFlagsDisablePodmanReadOnlyTmpfs(t *testing.T) {
	t.Parallel()
	podman, err := buildRunArgsForTest(validRunFlagSpec(), attempt.BackendPodman)
	if err != nil || !slices.Contains(podman, podmanNoReadOnlyTmpfs) {
		t.Fatalf("podman argv = %v, %v, want %s", podman, err, podmanNoReadOnlyTmpfs)
	}
	docker, err := buildRunArgsForTest(validRunFlagSpec(), attempt.BackendDocker)
	hasTmpfsFlag := func(arg string) bool { return strings.HasPrefix(arg, "--read-only-tmpfs") }
	if err != nil || slices.ContainsFunc(docker, hasTmpfsFlag) {
		t.Fatalf("docker argv = %v, %v, want no --read-only-tmpfs flag", docker, err)
	}
}

func TestRunFlagsStayMountFree(t *testing.T) {
	t.Parallel()
	args, err := buildRunArgsForTest(validRunFlagSpec(), attempt.BackendPodman)
	if err != nil {
		t.Fatalf("buildRunArgsForTest: %v", err)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--mount") || strings.HasPrefix(arg, "--env-file") ||
			strings.HasPrefix(arg, "--userns") || strings.HasPrefix(arg, "EXA_") {
			t.Fatalf("base run argv carries worker flag %q in %v", arg, args)
		}
	}
}

func TestRunFlagsRejectHostileSpec(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*attempt.AttemptSpec)
	}{
		{name: "non-UUIDv4 attempt id", mutate: func(s *attempt.AttemptSpec) { s.AttemptID = "--privileged" }},
		{name: "tmpfs option injection", mutate: func(s *attempt.AttemptSpec) { s.ScratchLimit = "64m,exec,suid" }},
		{name: "zero pids limit", mutate: func(s *attempt.AttemptSpec) { s.PIDsLimit = 0 }},
		{name: "excessive pids limit", mutate: func(s *attempt.AttemptSpec) { s.PIDsLimit = 99999 }},
		{name: "invalid memory limit", mutate: func(s *attempt.AttemptSpec) { s.MemoryLimit = "256m --privileged" }},
		{name: "invalid cpus limit", mutate: func(s *attempt.AttemptSpec) { s.CPUsLimit = "0" }},
		{name: "invalid nofile limit", mutate: func(s *attempt.AttemptSpec) { s.NofileLimit = "512:256" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := validRunFlagSpec()
			tc.mutate(&spec)
			if _, err := buildRunArgsForTest(spec, attempt.BackendPodman); err == nil {
				t.Fatalf("buildRunArgsForTest accepted hostile spec (%s)", tc.name)
			}
		})
	}
}
