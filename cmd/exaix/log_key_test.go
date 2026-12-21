//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	logKeyStorePrefix = "secret-tool store --label=exaix-journal-signing " +
		"application exaix purpose journal-signing workspace "
	logKeyUsageLine = "usage: exactl log key init [--config <path>]\n"
	logKeySeedBytes = 32
)

func runExactlInDir(
	t *testing.T, binary, dir string, env []string, args ...string,
) result {
	t.Helper()
	command := exec.CommandContext(t.Context(), controllerBinary(binary), args...)
	command.Dir = dir
	baseEnv := make([]string, 0, len(os.Environ())+len(env))
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, l1.EnvConfigPath+"=") {
			continue
		}
		baseEnv = append(baseEnv, entry)
	}
	baseEnv = append(baseEnv, env...)
	command.Env = baseEnv
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	code := wantOK
	err := command.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func expectedConfigDigest(t *testing.T, configPath string) string {
	t.Helper()
	startup, configDir, err := loadDaemonStartupConfig(
		context.Background(), configPath, "trace-log-key", slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatal(err)
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := platform.WorkspaceRootDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	return string(digest)
}

func assertLogKeyInitSuccess(t *testing.T, got result, expectedDigest string) {
	t.Helper()
	if got.code != wantOK {
		t.Fatalf("log key init: code=%d stdout=%q stderr=%q", got.code, got.stdout, got.stderr)
	}
	if got.stderr != logKeyStorePrefix+expectedDigest+"\n" {
		t.Fatalf("log key init stderr = %q, want store command for %q", got.stderr, expectedDigest)
	}
	if !strings.HasSuffix(got.stdout, "\n") || strings.Count(got.stdout, "\n") != 1 {
		t.Fatalf("log key init stdout = %q, want one seed line", got.stdout)
	}
	encoded := strings.TrimSuffix(got.stdout, "\n")
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(seed) != logKeySeedBytes {
		t.Fatalf("log key init seed = %q, decoded length %d, err=%v", got.stdout, len(seed), err)
	}
	if strings.Contains(got.stderr, encoded) {
		t.Fatalf("log key init leaked the seed in stderr: %q", got.stderr)
	}
}

func TestLogKeyInitPrintsSeedAndStoreCommand(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	before := treeDigest(t, root)
	expectedDigest := expectedConfigDigest(t, cfgPath)

	got := runExaix(t, controllerBinary(binary), "log", "key", "init", "--config", cfgPath)
	assertLogKeyInitSuccess(t, got, expectedDigest)
	if after := treeDigest(t, root); !sameTree(before, after) {
		t.Fatalf("log key init changed files: %v to %v", before, after)
	}

	for name, args := range map[string][]string{
		"unknown option":   {"log", "key", "init", "--unknown"},
		"missing value":    {"log", "key", "init", "--config"},
		"duplicate config": {"log", "key", "init", "--config", cfgPath, "--config", cfgPath},
		"extra positional": {"log", "key", "init", "extra"},
		"empty config":     {"log", "key", "init", "--config="},
		"option as value":  {"log", "key", "init", "--config", "--unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := runExaix(t, controllerBinary(binary), args...)
			if got.code != wantUsage || got.stdout != "" || got.stderr != logKeyUsageLine {
				t.Fatalf("%v = %+v, want exit %d, no stdout and %q",
					args, got, wantUsage, logKeyUsageLine)
			}
		})
	}
}

func TestLogKeyInitWorkspaceMatchesDaemon(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cwd := t.TempDir()
	configDir := t.TempDir()
	workspace := filepath.Join(configDir, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(configDir, "alias")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeDaemonConfig(t, configDir, "[system]\nroot = \"alias\"\n")
	expected := expectedConfigDigest(t, cfgPath)

	got := runExactlInDir(t, binary, cwd, nil, "log", "key", "init", "--config", cfgPath)
	assertLogKeyInitSuccess(t, got, expected)
	got = runExactlInDir(t, binary, cwd, nil, "log", "key", "init", "--config="+cfgPath)
	assertLogKeyInitSuccess(t, got, expected)

	defaultDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(defaultDir, "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	defaultCfg := writeDaemonConfig(t, defaultDir, "[system]\nroot = \"workspace\"\n")
	expectedDefault := expectedConfigDigest(t, defaultCfg)
	got = runExactlInDir(t, binary, defaultDir, nil, "log", "key", "init")
	assertLogKeyInitSuccess(t, got, expectedDefault)

	envDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(envDir, "env-workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	envCfg := filepath.Join(envDir, "env.config.toml")
	if err := os.WriteFile(envCfg, []byte("[system]\nroot = \"env-workspace\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envExpected := expectedConfigDigest(t, envCfg)
	got = runExactlInDir(
		t, binary, defaultDir, []string{l1.EnvConfigPath + "=" + envCfg}, "log", "key", "init",
	)
	assertLogKeyInitSuccess(t, got, envExpected)
	got = runExactlInDir(
		t, binary, defaultDir, []string{l1.EnvConfigPath + "=" + envCfg},
		"log", "key", "init", "--config", cfgPath,
	)
	assertLogKeyInitSuccess(t, got, expected)

	invalidCfg := filepath.Join(t.TempDir(), "invalid.toml")
	if err := os.WriteFile(invalidCfg, []byte("[system\nroot = \"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingRootCfg := writeDaemonConfig(t, t.TempDir(), "[system]\nroot = \"absent-workspace\"\n")
	fileRootDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(fileRootDir, "plain.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileRootCfg := writeDaemonConfig(t, fileRootDir, "[system]\nroot = \"plain.txt\"\n")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"missing config": {
			args: []string{"log", "key", "init", "--config", filepath.Join(cwd, "absent.toml")},
			want: "log key error: config_invalid\n",
		},
		"invalid config": {
			args: []string{"log", "key", "init", "--config", invalidCfg},
			want: "log key error: config_invalid\n",
		},
		"missing root": {
			args: []string{"log", "key", "init", "--config", missingRootCfg},
			want: "log key error: root_invalid\n",
		},
		"file root": {
			args: []string{"log", "key", "init", "--config", fileRootCfg},
			want: "log key error: root_invalid\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := runExactlInDir(t, binary, cwd, nil, tc.args...)
			if got.code != wantInvalid || got.stdout != "" || got.stderr != tc.want {
				t.Fatalf("%v = %+v, want exit %d, no stdout and %q",
					tc.args, got, wantInvalid, tc.want)
			}
		})
	}
}
