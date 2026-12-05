package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

const (
	agentWord                 = "agent"
	agentProbeWord            = "probe"
	agentSyntax               = "exaix agent probe"
	agentProbeErrPrefix       = "agent probe error: "
	agentProbeTokenMissing    = "token_missing"
	agentProbeMangledAccepted = "wrong_token_accepted"
	agentProbePingRefused     = "ping_refused"
	agentProbeReportRefused   = "report_refused"
	agentProbeAssetsInvalid   = "assets_invalid"
	agentProbeHostVisible     = "host_control_file_visible"
	agentProbeWriteFailed     = "result_write_failed"
	agentProbeResultName      = "probe.json"
	agentProbeTempPattern     = ".probe-*.json"
	agentWriteCheckPattern    = ".exaix-write-check-*"
	agentProbeMaxScan         = 1024
	hexDigitZero              = '0'
	hexDigitOne               = "1"
	hexDigitZeroText          = "0"
)

// agentHostControlFiles are daemon file names that must never be visible inside a worker.
func agentHostControlFiles() []string {
	return []string{daemonhost.SocketFileName, daemonhost.JournalFileName}
}

// agentProbePaths names the container paths and the token of one probe run.
type agentProbePaths struct {
	socket    string
	assets    string
	staging   string
	token     string
	scanRoots []string
}

// agentProbeResult is the staged probe.json file.
type agentProbeResult struct {
	Assets              int  `json:"assets"`
	AssetsReadOnly      bool `json:"assets_read_only"`
	UnauthorizedRefused bool `json:"unauthorized_refused"`
}

func isAgentCommand(args []string) bool {
	return len(args) >= 1 && args[0] == agentWord
}

// runAgent dispatches one worker subcommand. The only subcommand is probe.
func runAgent(args []string, stderr io.Writer) int {
	if len(args) != 1 || args[0] != agentProbeWord {
		return writeLine(stderr, "usage: "+agentSyntax, exitUsage)
	}
	if err := (runtime.Bootstrap{}).Run(sdk.RoleAgent); err != nil {
		return writeLine(stderr, err.Error(), exitFailure)
	}
	return runAgentProbe(context.Background(), agentProbePaths{
		socket:  attempt.ContainerWorkerSocket,
		assets:  attempt.ContainerAssetsDir,
		staging: attempt.ContainerStagingDir,
		token:   os.Getenv(attempt.EnvAttemptToken),
		scanRoots: []string{
			attempt.ContainerAssetsDir, attempt.ContainerStagingDir, filepath.Dir(attempt.ContainerWorkerSocket),
			filepath.Dir(attempt.ContainerExecutable), attempt.ContainerScratchDir,
		},
	}, stderr)
}

// runAgentProbe proves the worker boundary from inside the container and reports the asset digests.
func runAgentProbe(ctx context.Context, paths agentProbePaths, stderr io.Writer) int {
	if paths.token == "" {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeTokenMissing, exitFailure)
	}
	if reason := probeTokenCheck(ctx, paths); reason != "" {
		return writeLine(stderr, agentProbeErrPrefix+reason, exitFailure)
	}
	if hostControlFileVisible(paths.scanRoots) {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeHostVisible, exitFailure)
	}
	digests, err := digestAssets(paths.assets)
	if err != nil {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeAssetsInvalid, exitFailure)
	}
	report := attempt.WorkerReport{Assets: digests, AssetsReadOnly: assetsReadOnly(paths.assets)}
	resp, err := workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpReportResult, Token: paths.token, Report: &report,
	})
	if err != nil || !resp.OK {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeReportRefused, exitFailure)
	}
	result := agentProbeResult{
		Assets: len(digests), AssetsReadOnly: report.AssetsReadOnly, UnauthorizedRefused: true,
	}
	if err := writeProbeResult(paths.staging, result); err != nil {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeWriteFailed, exitFailure)
	}
	return exitOK
}

// probeTokenCheck expects a wrong token to be refused and the real token to be accepted.
func probeTokenCheck(ctx context.Context, paths agentProbePaths) string {
	wrong, err := workeripc.Send(ctx, paths.socket, workeripc.Request{
		Op: attempt.IPCOpPing, Token: mangledToken(paths.token),
	})
	if err != nil || wrong.OK || wrong.Error != attempt.IPCReasonUnauthorized {
		return agentProbeMangledAccepted
	}
	accepted, err := workeripc.Send(ctx, paths.socket, workeripc.Request{Op: attempt.IPCOpPing, Token: paths.token})
	if err != nil || !accepted.OK {
		return agentProbePingRefused
	}
	return ""
}

// mangledToken changes the last character, so the token keeps its length and format.
func mangledToken(token string) string {
	last := hexDigitOne
	if token[len(token)-1] != hexDigitZero {
		last = hexDigitZeroText
	}
	return token[:len(token)-1] + last
}

// hostControlFileVisible walks the roots, bounded by agentProbeMaxScan entries, for daemon control file names.
func hostControlFileVisible(roots []string) bool {
	seen := 0
	visible := false
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // An unreadable entry hides nothing the probe could read.
			}
			seen++
			if slices.Contains(agentHostControlFiles(), entry.Name()) {
				visible = true
			}
			if visible || seen > agentProbeMaxScan {
				return fs.SkipAll
			}
			return nil
		})
	}
	return visible || seen > agentProbeMaxScan
}

// digestAssets returns the SHA-256 digest of every regular file, refusing links and more than MaxAssetFiles files.
func digestAssets(root string) ([]attempt.AssetDigest, error) {
	var digests []attempt.AssetDigest
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || len(digests) >= attempt.MaxAssetFiles {
			return errProbeAssets
		}
		digest, err := digestFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		digests = append(digests, attempt.AssetDigest{Path: filepath.ToSlash(rel), SHA256: digest})
		return nil
	})
	return digests, err
}

var errProbeAssets = errors.New(agentProbeAssetsInvalid)

func digestFile(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- The path comes from walking the read-only assets mount.
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, attempt.MaxAssetBytes+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// assetsReadOnly tries to create a file in the assets root and reports whether that failed.
func assetsReadOnly(root string) bool {
	file, err := os.CreateTemp(root, agentWriteCheckPattern)
	if err != nil {
		return true
	}
	_ = file.Close()
	_ = os.Remove(file.Name())
	return false
}

// writeProbeResult writes probe.json through a temporary file and a rename.
func writeProbeResult(staging string, result agentProbeResult) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(staging, agentProbeTempPattern)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return err
	}
	if err = file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return err
	}
	return os.Rename(file.Name(), filepath.Join(staging, agentProbeResultName))
}
