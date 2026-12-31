//go:build linux

package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/dostark/exaix-go/internal/attempt"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	modeAContainerWorkDir   = "/work"
	modeAContainerIPCDir    = "/run/exaix"
	modeAContainerProxySock = "/run/exaix/" + egress.ProxySocketName
	modeAIPCDirPerm         = 0o711
	modeAPIDsLimit          = "256"
	modeABasePodmanArgsCap  = 28
	modeAEnvArgPair         = 2
)

func (d *BrokeredDelegateDriver) executeModeA(
	ctx context.Context,
	cancelExec context.CancelFunc,
	manifest schemas.HarnessManifest,
	req harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	if err := attempt.ValidateImageDigest(manifest.WorkerImage); err != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("mode A worker_image: %w", err)
	}
	if d.cfg.Sender == nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("%w: egress sender required for Mode A", ErrInvalidDriverRequest)
	}

	hostExe, err := d.resolveHostExecutable()
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}
	podmanBin, err := d.resolvePodmanBinary()
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}

	ipcDir, cleanupIPC, err := ensureModeAIPCDir(req.IPCDir)
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}
	defer cleanupIPC()

	proxySrv, err := egress.NewProxyServer(d.cfg.Sender, egress.ProxyServerConfig{
		AttemptID:         req.AttemptID,
		SocketDir:         ipcDir,
		UpstreamOrigin:    req.UpstreamOrigin,
		AllowLoopbackTest: req.AllowLoopbackTest,
		CredentialRef:     req.CredentialRef,
		CredentialHeader:  req.CredentialHeader,
		CredentialPrefix:  req.CredentialPrefix,
		AttemptToken:      req.AttemptToken,
		AllowedPeerUIDs:   req.AllowedPeerUIDs,
		SensitivityTaint:  req.SensitivityTaint,
		Logger:            d.logger,
		OnLeakAbort: func(_ *egress.SSESecretAbortError) {
			cancelExec()
		},
	})
	if err != nil {
		return harnesspkg.ExecuteResult{}, fmt.Errorf("start mode A proxy server: %w", err)
	}

	proxyCtx, cancelProxy := context.WithCancel(context.WithoutCancel(ctx))
	var proxyWG sync.WaitGroup
	proxyWG.Go(func() { _ = proxySrv.Serve(proxyCtx) })
	defer func() {
		cancelProxy()
		_ = proxySrv.Close()
		proxyWG.Wait()
	}()

	podmanArgs, err := buildModeAPodmanArgs(d.cfg.PodmanPrefixArg, manifest, req.WorkDir, hostExe, ipcDir)
	if err != nil {
		return harnesspkg.ExecuteResult{}, err
	}
	podmanEnv := buildScrubbedModeAPodmanEnv(d.cfg.HostEnv())
	res, runErr := runHarnessCommand(ctx, harnessCommandSpec{
		manifest: manifest,
		cmdDir:   req.WorkDir,
		acpCwd:   modeAContainerWorkDir,
		prompt:   req.Prompt,
		binary:   podmanBin,
		args:     podmanArgs,
		env:      podmanEnv,
	})

	if leakErr := proxySrv.LeakAbortErr(); leakErr != nil {
		res.LeakAborted = true
		if sseErr, ok := errors.AsType[*egress.SSESecretAbortError](leakErr); ok {
			res.LeakReason = sseErr.Reason
		} else {
			res.LeakReason = leakErr.Error()
		}
		return res, nil
	}
	return res, runErr
}

func (d *BrokeredDelegateDriver) resolveHostExecutable() (string, error) {
	if d.cfg.HostExecutable != "" {
		return d.cfg.HostExecutable, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve host exaix executable: %w", err)
	}
	return exe, nil
}

func (d *BrokeredDelegateDriver) resolvePodmanBinary() (string, error) {
	if d.cfg.PodmanBinary != "" {
		return d.cfg.PodmanBinary, nil
	}
	bin, ok := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !ok {
		return "", attempt.ErrUnsupportedProfile
	}
	return bin, nil
}

func ensureModeAIPCDir(requested string) (dir string, cleanup func(), err error) {
	if requested != "" {
		info, lstatErr := os.Lstat(requested)
		if lstatErr != nil {
			return "", func() {}, fmt.Errorf("lstat ipc dir: %w", lstatErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", func() {}, fmt.Errorf("%w: ipc dir must be a non-symlink directory", ErrInvalidDriverRequest)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != os.Geteuid() {
			return "", func() {}, fmt.Errorf("%w: ipc dir must be owned by current euid", ErrInvalidDriverRequest)
		}
		if chmodErr := os.Chmod(requested, modeAIPCDirPerm); chmodErr != nil {
			return "", func() {}, fmt.Errorf("chmod ipc dir: %w", chmodErr)
		}
		return requested, func() {}, nil
	}
	tmp, mkErr := os.MkdirTemp("", "exaix-harness-ipc-*")
	if mkErr != nil {
		return "", func() {}, fmt.Errorf("create ipc dir: %w", mkErr)
	}
	if chmodErr := os.Chmod(tmp, modeAIPCDirPerm); chmodErr != nil {
		_ = os.RemoveAll(tmp)
		return "", func() {}, fmt.Errorf("chmod ipc dir: %w", chmodErr)
	}
	return tmp, func() { _ = os.RemoveAll(tmp) }, nil
}

func buildModeAPodmanArgs(
	prefixArg string, manifest schemas.HarnessManifest, workDir, hostExe, ipcDir string,
) ([]string, error) {
	cleanWork := filepath.Clean(workDir)
	cleanExe := filepath.Clean(hostExe)
	cleanIPC := filepath.Clean(ipcDir)
	for _, p := range []string{cleanWork, cleanExe, cleanIPC} {
		if strings.Contains(p, ":") {
			return nil, fmt.Errorf("%w: mount path contains colon", ErrInvalidDriverRequest)
		}
	}
	args := make([]string, 0, len(manifest.Args)+len(manifest.UDSProxyEnv)*modeAEnvArgPair+modeABasePodmanArgsCap)
	if prefixArg != "" {
		args = append(args, prefixArg)
	}
	args = append(args,
		"run", "--rm", "-i",
		"--entrypoint=",
		"--pull=never",
		"--ipc=none",
		"--network=none",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--pids-limit="+modeAPIDsLimit,
		"--workdir="+modeAContainerWorkDir,
		"-v", cleanWork+":"+modeAContainerWorkDir+":rw",
		"-v", cleanExe+":"+attempt.ContainerExecutable+":ro",
		"-v", cleanIPC+":"+modeAContainerIPCDir+":rw",
		manifest.WorkerImage,
		attempt.ContainerExecutable, "agent", "proxy",
		"--socket", modeAContainerProxySock,
	)
	envKeys := make([]string, 0, len(manifest.UDSProxyEnv))
	for k := range manifest.UDSProxyEnv {
		envKeys = append(envKeys, k)
	}
	slices.Sort(envKeys)
	for _, k := range envKeys {
		args = append(args, "--env", k+"="+manifest.UDSProxyEnv[k])
	}
	args = append(args, "--", manifest.Binary)
	args = append(args, manifest.Args...)
	return args, nil
}

// buildScrubbedModeAPodmanEnv constructs a minimal allowlisted host environment for the podman CLI,
// stripping EXAIX_CLIENT_TOKEN, EXA_*, EXAIX_*, and undeclared host provider keys.
func buildScrubbedModeAPodmanEnv(hostEnv []string) []string {
	merged := make(map[string]string)
	for _, entry := range hostEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !isAllowedModeAPodmanEnvKey(k) {
			continue
		}
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func isAllowedModeAPodmanEnvKey(key string) bool {
	if isForbiddenExaixEnvKey(key) {
		return false
	}
	switch key {
	case envKeyPATH, "HOME", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE", "TERM", "TZ", "USER", "LOGNAME",
		"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
		"CONTAINER_HOST", "CONTAINERS_CONF", "CONTAINERS_STORAGE_CONF", "CONTAINERS_REGISTRIES_CONF":
		return true
	default:
		return false
	}
}
