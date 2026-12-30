//go:build linux

package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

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
	modeABasePodmanArgsCap  = 24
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

	podmanArgs := buildModeAPodmanArgs(d.cfg.PodmanPrefixArg, manifest, req.WorkDir, hostExe, ipcDir)
	res, runErr := runHarnessCommand(ctx, manifest, req.WorkDir, req.Prompt, podmanBin, podmanArgs, d.cfg.HostEnv())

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
) []string {
	args := make([]string, 0, len(manifest.Args)+len(manifest.UDSProxyEnv)*modeAEnvArgPair+modeABasePodmanArgsCap)
	if prefixArg != "" {
		args = append(args, prefixArg)
	}
	args = append(args,
		"run", "--rm", "-i",
		"--network=none",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--workdir="+modeAContainerWorkDir,
		"-v", filepath.Clean(workDir)+":"+modeAContainerWorkDir+":rw",
		"-v", filepath.Clean(hostExe)+":"+attempt.ContainerExecutable+":ro",
		"-v", filepath.Clean(ipcDir)+":"+modeAContainerIPCDir+":rw",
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
	return args
}
