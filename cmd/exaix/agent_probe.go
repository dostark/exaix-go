package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
	"github.com/dostark/exaix-go/runtime"
	"github.com/dostark/exaix-go/sdk"
)

const (
	agentWord                      = "agent"
	agentProbeWord                 = "probe"
	agentSyntax                    = "exaix agent <probe|complete|plan>"
	agentProbeErrPrefix            = "agent probe error: "
	agentProbeTokenMissing         = "token_missing"
	agentProbeMangledAccepted      = "wrong_token_accepted"
	agentProbePingRefused          = "ping_refused"
	agentProbeReportRefused        = "report_refused"
	agentProbeAssetsInvalid        = "assets_invalid"
	agentProbeHostVisible          = "host_control_file_visible"
	agentProbeWriteFailed          = "result_write_failed"
	agentProbeNetworkReachable     = "network_reachable"
	agentProbeRootWritable         = "root_writable"
	agentProbeHostEnvVisible       = "host_env_visible"
	agentProbeRuntimeSocketVisible = "runtime_socket_visible"
	// TEST-NET-1 address: no isolated worker has a route to it.
	agentProbeNoRouteAddr  = "192.0.2.1:9"
	agentProbeUDP          = "udp"
	agentEnvSeparator      = "="
	agentProbeResultName   = "probe.json"
	agentProbeTempPattern  = ".probe-*.json"
	agentWriteCheckPattern = ".exaix-write-check-*"
	agentProbeMaxScan      = 1024
	agentMountInfoPath     = "/proc/self/mountinfo"
	agentMountReadOnly     = "ro"
	agentMountOptionSep    = ","
	mountInfoPointField    = 4
	mountInfoOptionsField  = 5
	hexDigitZero           = '0'
	hexDigitOne            = "1"
	hexDigitZeroText       = "0"
	rootMountPoint         = "/"
	envNamePath            = "PATH"
	envNameHostname        = "HOSTNAME"
	envNameHome            = "HOME"
	envNameTerm            = "TERM"
	envNameContainer       = "container"
)

// agentHostControlFiles are daemon file names that must never be visible inside a worker.
func agentHostControlFiles() []string {
	return []string{daemonhost.SocketFileName, daemonhost.JournalFileName}
}

// agentWritableCandidates are root file system paths that the runtime may mount writable. They must stay read-only.
func agentWritableCandidates() []string { return []string{"/", "/run", "/var/tmp", "/dev/shm"} }

// agentAbsentPaths are OCI runtime sockets and the host user runtime directory. None may exist in a worker.
func agentAbsentPaths() []string {
	return []string{"/run/podman/podman.sock", "/var/run/docker.sock", "/run/docker.sock", "/run/user"}
}

// agentAllowedEnv lists the only environment names a worker may see: the token and the runtime defaults.
func agentAllowedEnv() []string {
	return []string{attempt.EnvAttemptToken, envNamePath, envNameHostname, envNameHome, envNameTerm, envNameContainer}
}

// agentProbePaths names the container paths and the token of one probe run.
type agentProbePaths struct {
	socket    string
	assets    string
	staging   string
	token     string
	mountinfo string
	scanRoots []string
	isolation agentIsolation
}

// agentIsolation holds the inputs of the in-worker isolation checks, so tests can replace them.
type agentIsolation struct {
	interfaces func() ([]net.Interface, error)
	dialUDP    func(context.Context) error
	environ    []string
	writeDirs  []string
	absent     []string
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

// runAgent dispatches the probe or completion entry point.
func runAgent(args []string, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != agentProbeWord && args[0] != agentCompleteWord && args[0] != agentPlanWord) {
		return writeLine(stderr, "usage: "+agentSyntax, exitUsage)
	}
	if err := (runtime.Bootstrap{}).Run(sdk.RoleAgent); err != nil {
		return writeLine(stderr, err.Error(), exitFailure)
	}
	if args[0] == agentCompleteWord {
		return runAgentComplete(context.Background(), completionAgentPaths(), stderr)
	}
	if args[0] == agentPlanWord {
		return runAgentPlan(context.Background(), completionAgentPaths(), stderr)
	}
	return runAgentProbe(context.Background(), agentProbePaths{
		socket:    attempt.ContainerWorkerSocket,
		assets:    attempt.ContainerAssetsDir,
		staging:   attempt.ContainerStagingDir,
		token:     os.Getenv(attempt.EnvAttemptToken),
		mountinfo: agentMountInfoPath,
		scanRoots: []string{
			attempt.ContainerAssetsDir, attempt.ContainerStagingDir, filepath.Dir(attempt.ContainerWorkerSocket),
			filepath.Dir(attempt.ContainerExecutable), attempt.ContainerScratchDir,
		},
		isolation: agentIsolation{
			interfaces: net.Interfaces,
			dialUDP:    dialNoRoute,
			environ:    os.Environ(),
			writeDirs:  agentWritableCandidates(),
			absent:     agentAbsentPaths(),
		},
	}, stderr)
}

// runAgentProbe proves the worker boundary from inside the container and reports the asset digests.
func runAgentProbe(ctx context.Context, paths agentProbePaths, stderr io.Writer) int {
	if paths.token == "" {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeTokenMissing, exitFailure)
	}
	holdProbe(ctx, paths)
	if reason := probeTokenCheck(ctx, paths); reason != "" {
		return writeLine(stderr, agentProbeErrPrefix+reason, exitFailure)
	}
	if hostControlFileVisible(paths.scanRoots) {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeHostVisible, exitFailure)
	}
	if reason := isolationCheck(ctx, paths.isolation, paths.mountinfo); reason != "" {
		return writeLine(stderr, agentProbeErrPrefix+reason, exitFailure)
	}
	digests, err := digestAssets(paths.assets)
	if err != nil {
		return writeLine(stderr, agentProbeErrPrefix+agentProbeAssetsInvalid, exitFailure)
	}
	report := attempt.WorkerReport{Assets: digests, AssetsReadOnly: assetsReadOnly(paths.assets, paths.mountinfo)}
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

// isolationCheck proves network, root file system, environment and runtime socket isolation inside the worker.
// It returns the reason of the first failed check, or an empty string.
func isolationCheck(ctx context.Context, iso agentIsolation, mountinfo string) string {
	switch {
	case networkReachable(ctx, iso):
		return agentProbeNetworkReachable
	case rootWritable(mountinfo, iso.writeDirs):
		return agentProbeRootWritable
	case hostEnvVisible(iso.environ):
		return agentProbeHostEnvVisible
	case anyPathExists(iso.absent):
		return agentProbeRuntimeSocketVisible
	}
	return ""
}

// networkReachable reports a non-loopback interface, an unreadable interface list or a route to a public address.
func networkReachable(ctx context.Context, iso agentIsolation) bool {
	ifaces, err := iso.interfaces()
	if err != nil {
		return true
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback == 0 {
			return true
		}
	}
	return iso.dialUDP(ctx) == nil
}

// dialNoRoute connects a UDP socket to a TEST-NET-1 address. Without a route the connect fails at once.
func dialNoRoute(ctx context.Context) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, agentProbeUDP, agentProbeNoRouteAddr)
	if err != nil {
		return err
	}
	return conn.Close()
}

// rootWritable requires a read-only root mount, read-only own mounts for dirs and a failed file creation in each.
func rootWritable(mountinfo string, dirs []string) bool {
	if !mountReadOnly(mountinfo, rootMountPoint) {
		return true
	}
	for _, dir := range dirs {
		if mountListed(mountinfo, dir) && !mountReadOnly(mountinfo, dir) {
			return true
		}
		if file, err := os.CreateTemp(dir, agentWriteCheckPattern); err == nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
			return true
		}
	}
	return false
}

// mountListed reports whether mountinfo has an entry for mountPoint.
func mountListed(mountinfo, mountPoint string) bool {
	file, err := os.Open(mountinfo) // #nosec G304 -- The path is the fixed procfs file or a test fixture.
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) > mountInfoPointField && fields[mountInfoPointField] == mountPoint {
			return true
		}
	}
	return false
}

// hostEnvVisible reports an environment name outside agentAllowedEnv.
func hostEnvVisible(environ []string) bool {
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, agentEnvSeparator)
		if !slices.Contains(agentAllowedEnv(), name) {
			return true
		}
	}
	return false
}

// anyPathExists reports whether any path exists, without following a final link.
func anyPathExists(paths []string) bool {
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			return true
		}
	}
	return false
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

// assetsReadOnly requires a read-only mount of the assets root and a failed file creation in it.
func assetsReadOnly(root, mountinfo string) bool {
	if !mountReadOnly(mountinfo, root) {
		return false
	}
	file, err := os.CreateTemp(root, agentWriteCheckPattern)
	if err != nil {
		return true
	}
	_ = file.Close()
	_ = os.Remove(file.Name())
	return false
}

// mountReadOnly reports whether the last mountinfo entry for mountPoint has the ro option.
// A missing entry or an unreadable file counts as writable.
func mountReadOnly(mountinfo, mountPoint string) bool {
	file, err := os.Open(mountinfo) // #nosec G304 -- The path is the fixed procfs file or a test fixture.
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	return mountEntryReadOnly(file, mountPoint)
}

// mountEntryReadOnly parses mountinfo lines from r.
func mountEntryReadOnly(r io.Reader, mountPoint string) bool {
	readOnly := false
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) <= mountInfoOptionsField || fields[mountInfoPointField] != mountPoint {
			continue
		}
		options := strings.Split(fields[mountInfoOptionsField], agentMountOptionSep)
		readOnly = slices.Contains(options, agentMountReadOnly)
	}
	return readOnly && scanner.Err() == nil
}

// writeProbeResult writes probe.json through a temporary file and a rename.
func writeProbeResult(staging string, result agentProbeResult) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return writeStagedResult(staging, agentProbeTempPattern, agentProbeResultName, data)
}

func writeStagedResult(staging, pattern, resultName string, data []byte) error {
	file, err := os.CreateTemp(staging, pattern)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(staging, resultName))
}
