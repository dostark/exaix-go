//go:build linux

package oci

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	osLinux         = "linux"
	cgroupVersionV2 = "v2"
	cgroupVersion2  = "2"
	seccompEnabled  = "enabled"
	seccompDisabled = "disabled"
	lsmAppArmor     = "apparmor"
	lsmSELinux      = "selinux"
	lsmNone         = "none"
)

type podmanInfo struct {
	Version struct {
		Version string `json:"Version"`
	} `json:"version"`
	Host struct {
		OS            string `json:"os"`
		Arch          string `json:"arch"`
		Kernel        string `json:"kernel"`
		CgroupVersion string `json:"cgroupVersion"`
		Security      struct {
			Rootless        bool `json:"rootless"`
			SeccompEnabled  bool `json:"seccompEnabled"`
			AppArmorEnabled bool `json:"apparmorEnabled"`
			SELinuxEnabled  bool `json:"selinuxEnabled"`
		} `json:"security"`
	} `json:"host"`
}

type dockerInfo struct {
	ServerVersion   string   `json:"ServerVersion"`
	KernelVersion   string   `json:"KernelVersion"`
	OSType          string   `json:"OSType"`
	Architecture    string   `json:"Architecture"`
	CgroupVersion   string   `json:"CgroupVersion"`
	SwapLimit       bool     `json:"SwapLimit"`
	SecurityOptions []string `json:"SecurityOptions"`
}

func (a *Adapter) attestHostProfile(
	ctx context.Context, preferred attempt.BackendKind,
) (attempt.ProfileAttestation, error) {
	candidates := backendCandidates(preferred)
	var fallback *attempt.ProfileAttestation
	for _, cand := range candidates {
		prof, ok := a.probeBackend(ctx, cand)
		if !ok {
			continue
		}
		if prof.Qualified {
			a.mu.Lock()
			a.activeBackend = cand
			a.activeProfile = prof
			a.swapLimit = prof.SwapLimit
			a.mu.Unlock()
			return prof, nil
		}
		if fallback == nil {
			copied := prof
			fallback = &copied
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return attempt.ProfileAttestation{
		Backend:      preferred,
		ProfileClass: attempt.ProfileClassUnsupported,
		Qualified:    false,
		Reasons:      []string{attempt.ReasonUnqualifiedBackend},
	}, nil
}

func backendCandidates(preferred attempt.BackendKind) []attempt.BackendKind {
	switch preferred {
	case attempt.BackendPodman:
		return []attempt.BackendKind{attempt.BackendPodman}
	case attempt.BackendDocker:
		return []attempt.BackendKind{attempt.BackendDocker}
	case attempt.BackendAuto:
		return []attempt.BackendKind{attempt.BackendPodman, attempt.BackendDocker}
	default:
		return nil
	}
}

func (a *Adapter) probeBackend(ctx context.Context, backend attempt.BackendKind) (attempt.ProfileAttestation, bool) {
	req := l1.ProcessRequest{
		Executable:     string(backend),
		Args:           []string{"info", "--format", "json"},
		Environment:    a.hostEnvCopy(),
		MaxOutputBytes: l1.MaxProcessOutputBytes,
		Timeout:        attempt.DefaultQualifyTimeout,
	}
	out, err := a.runner.Run(ctx, req)
	if err != nil || out.ExitCode != 0 || strings.TrimSpace(out.Stdout) == "" {
		return attempt.ProfileAttestation{}, false
	}
	if backend == attempt.BackendPodman {
		return parsePodmanInfo(out.Stdout)
	}
	return parseDockerInfo(out.Stdout)
}

func parsePodmanInfo(raw string) (attempt.ProfileAttestation, bool) {
	var info podmanInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil || info.Version.Version == "" {
		return attempt.ProfileAttestation{}, false
	}
	profileClass := attempt.ProfileClassLinuxRootful
	if info.Host.Security.Rootless {
		profileClass = attempt.ProfileClassLinuxRootless
	}
	seccomp := seccompDisabled
	if info.Host.Security.SeccompEnabled {
		seccomp = seccompEnabled
	}
	lsm := lsmNone
	switch {
	case info.Host.Security.AppArmorEnabled:
		lsm = lsmAppArmor
	case info.Host.Security.SELinuxEnabled:
		lsm = lsmSELinux
	}
	prof := attempt.ProfileAttestation{
		Backend:       attempt.BackendPodman,
		ProfileClass:  profileClass,
		Version:       info.Version.Version,
		KernelVersion: info.Host.Kernel,
		OSArch:        info.Host.OS + "/" + info.Host.Arch,
		Rootless:      info.Host.Security.Rootless,
		CgroupsV2:     info.Host.CgroupVersion == cgroupVersionV2 || info.Host.CgroupVersion == cgroupVersion2,
		SwapLimit:     false,
		Seccomp:       seccomp,
		LSM:           lsm,
		NetworkNone:   true,
	}
	return finalizeLinuxProfile(prof, info.Host.OS), true
}

func parseDockerInfo(raw string) (attempt.ProfileAttestation, bool) {
	var info dockerInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil || info.ServerVersion == "" {
		return attempt.ProfileAttestation{}, false
	}
	rootless, seccomp, lsm := parseDockerSecurityOptions(info.SecurityOptions)
	profileClass := attempt.ProfileClassLinuxRootful
	if rootless {
		profileClass = attempt.ProfileClassLinuxRootless
	}
	prof := attempt.ProfileAttestation{
		Backend:       attempt.BackendDocker,
		ProfileClass:  profileClass,
		Version:       info.ServerVersion,
		KernelVersion: info.KernelVersion,
		OSArch:        info.OSType + "/" + info.Architecture,
		Rootless:      rootless,
		CgroupsV2:     info.CgroupVersion == cgroupVersion2 || info.CgroupVersion == cgroupVersionV2,
		SwapLimit:     info.SwapLimit,
		Seccomp:       seccomp,
		LSM:           lsm,
		NetworkNone:   true,
	}
	return finalizeLinuxProfile(prof, info.OSType), true
}

func finalizeLinuxProfile(prof attempt.ProfileAttestation, osName string) attempt.ProfileAttestation {
	if !strings.EqualFold(osName, osLinux) || !prof.CgroupsV2 || prof.Seccomp != seccompEnabled {
		prof.Qualified = false
		prof.ProfileClass = attempt.ProfileClassUnsupported
		prof.Reasons = []string{attempt.ReasonUnsupportedProfile}
		return prof
	}
	prof.Qualified = true
	return prof
}

func parseDockerSecurityOptions(opts []string) (rootless bool, seccomp, lsm string) {
	seccomp = seccompDisabled
	lsm = lsmNone
	for _, opt := range opts {
		lower := strings.ToLower(opt)
		if strings.Contains(lower, "rootless") {
			rootless = true
		}
		if strings.Contains(lower, "seccomp") &&
			!strings.Contains(lower, "unconfined") &&
			!strings.Contains(lower, "disabled") {
			seccomp = seccompEnabled
		}
		if strings.Contains(lower, lsmAppArmor) {
			lsm = lsmAppArmor
		} else if strings.Contains(lower, lsmSELinux) {
			lsm = lsmSELinux
		}
	}
	return rootless, seccomp, lsm
}
