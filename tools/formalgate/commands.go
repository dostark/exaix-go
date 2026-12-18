package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	versionLinePrefix = "dafnygate "
	dafnyLinePrefix   = "dafny "
	versionSeparator  = "+"
	versionLineCount  = 2
)

func (w *wrapper) versionCommand(ctx context.Context, lock toolLock) (int, error) {
	assets, err := w.ensureAllAssets(ctx, lock)
	if err != nil {
		return 0, err
	}
	output, code, err := w.runCaptured(ctx, assets.gateBin, []string{commandVersion})
	if err != nil {
		return 0, err
	}
	if code != 0 {
		return code, nil
	}
	if verifyErr := verifyVersionOutput(output, lock); verifyErr != nil {
		return 0, verifyErr
	}
	_, err = fmt.Fprintf(w.stdout, "%s%s\n%s%s\n", versionLinePrefix, lock.Version,
		dafnyLinePrefix, lock.DafnyVersion)
	if err != nil {
		return 0, err
	}
	return 0, nil
}

func verifyVersionOutput(output string, lock toolLock) error {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < versionLineCount {
		return fmt.Errorf("unexpected version output %q", strings.TrimSpace(output))
	}
	first := strings.Fields(lines[0])
	second := strings.Fields(lines[1])
	if len(first) != 2 || first[0] != "dafnygate" || first[1] != lock.Version ||
		len(second) != 2 || second[0] != dafnyName || second[1] != lock.DafnyVersion {
		return fmt.Errorf("unexpected version output %q", strings.TrimSpace(output))
	}
	return nil
}

func (w *wrapper) checkDigestCommand(ctx context.Context, command parsedCommand, lock toolLock,
	profilePath string,
) (int, error) {
	dafnyPath, err := absoluteToolPath(command.dafny)
	if err != nil {
		return 0, err
	}
	if versionErr := w.verifyDafnyVersion(ctx, dafnyPath, lock.DafnyVersion); versionErr != nil {
		return 0, versionErr
	}
	assets, err := w.ensurePluginAndCLI(ctx, lock)
	if err != nil {
		return 0, err
	}
	args := []string{
		command.name,
		"-profile", profilePath,
		"-plugin", assets.pluginDLL,
		"-dafny", dafnyPath,
	}
	if command.lockPath != "" {
		args = append(args, "-lock", command.lockPath)
	}
	if command.approvedPath != "" {
		args = append(args, "-approved", command.approvedPath)
	}
	if command.goModuleName != "" {
		args = append(args, "-go-module-name", command.goModuleName)
	}
	if command.resourceSet {
		args = append(args, "-resource-limit", strconv.Itoa(command.resourceLimit))
	}
	args = append(args, command.folder)
	return w.runChild(ctx, assets.gateBin, args)
}

func (w *wrapper) corpusCommand(ctx context.Context, command parsedCommand, lock toolLock,
	profile gateProfile, profilePath string,
) (int, error) {
	dafnyPath, err := absoluteToolPath(command.dafny)
	if err != nil {
		return 0, err
	}
	if versionErr := w.verifyDafnyVersion(ctx, dafnyPath, lock.DafnyVersion); versionErr != nil {
		return 0, versionErr
	}
	assets, err := w.ensureAllAssets(ctx, lock)
	if err != nil {
		return 0, err
	}
	tempRoot, err := os.MkdirTemp("", corpusTempPrefix)
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(tempRoot) }()
	if extractErr := extractArchive(assets.corpusArchive, tempRoot); extractErr != nil {
		return 0, extractErr
	}
	if layoutErr := verifyCorpusArchiveLayout(tempRoot); layoutErr != nil {
		return 0, layoutErr
	}
	args, err := corpusRunnerArgs(tempRoot, assets, command, profile, profilePath, dafnyPath)
	if err != nil {
		return 0, err
	}
	return w.runChild(ctx, assets.corpusBin, args)
}

func corpusRunnerArgs(tempRoot string, assets verifiedAssets, command parsedCommand,
	profile gateProfile, profilePath, dafnyPath string,
) ([]string, error) {
	args := []string{
		"--corpus", tempRoot,
		"--profiles", strings.Join(profile.Profiles, ","),
		"--gate-cmd", assets.gateBin,
	}
	gateArgs := []string{
		commandCheck,
		"-profile", profilePath,
		"-plugin", assets.pluginDLL,
		"-dafny", dafnyPath,
		"-lock", "{lock}",
		"-approved", "{approved}",
		"-go-module-name", runnerModule,
		"{dafny_dir}",
	}
	for _, arg := range gateArgs {
		args = append(args, "--gate-arg", arg)
	}
	if command.parallelSet {
		value, err := strconvPositive(command.parallel)
		if err != nil {
			return nil, err
		}
		args = append(args, "--parallel", value)
	}
	if command.jsonOutput {
		args = append(args, "--json")
	}
	return args, nil
}

func (w *wrapper) verifyDafnyVersion(ctx context.Context, dafnyPath, want string) error {
	// #nosec G204,G702 -- dafnyPath names the operator-supplied pinned Dafny binary.
	cmd := exec.CommandContext(ctx, dafnyPath, "--version")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run dafny --version: %w", err)
	}
	firstLine, _, _ := strings.Cut(string(output), "\n")
	got := strings.TrimSpace(firstLine)
	if got != want && !strings.HasPrefix(got, want+versionSeparator) {
		return fmt.Errorf("dafny version %s, want %s", got, want)
	}
	return nil
}

func absoluteToolPath(name string) (string, error) {
	if name == "" {
		return "", errors.New("empty tool path")
	}
	if filepath.IsAbs(name) {
		return filepath.Clean(name), nil
	}
	if strings.ContainsRune(name, os.PathSeparator) {
		return filepath.Abs(name)
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("resolve tool %q: %w", name, err)
	}
	return resolved, nil
}

func (w *wrapper) runChild(ctx context.Context, name string, args []string) (int, error) {
	// #nosec G204,G702 -- The binary path comes from the verified cache and args are explicit.
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = w.stdin
	cmd.Stdout = w.stdout
	cmd.Stderr = w.stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), nil
	}
	return 0, fmt.Errorf("run %s: %w", name, err)
}

func (w *wrapper) runCaptured(ctx context.Context, name string, args []string) (output string, code int, runErr error) {
	// #nosec G204,G702 -- The binary path comes from the verified cache and args are explicit.
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = w.stderr
	err := cmd.Run()
	if err == nil {
		return out.String(), 0, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return out.String(), exitErr.ExitCode(), nil
	}
	return out.String(), 0, fmt.Errorf("run %s: %w", name, err)
}
