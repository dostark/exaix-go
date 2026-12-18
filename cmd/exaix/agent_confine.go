package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/workerconfine"
)

const (
	agentNetDevPath        = "/proc/net/dev"
	agentHostnamePath      = "/etc/hostname"
	agentLoopbackInterface = "lo"
	agentNetDevHeaderLines = 2
)

// ErrStaleMountVerification reports a mount snapshot whose bound set does not match.
var ErrStaleMountVerification = errors.New("stale_mount_verification")

var errWorkerNetworkReachable = errors.New("network_reachable")

type agentConfinementFailure int

const (
	agentConfinementOK agentConfinementFailure = iota
	agentConfinementMounts
	agentConfinementNetwork
	agentConfinementLandlock
)

// mountVerification binds a parsed mountinfo snapshot to the expected mount set.
type mountVerification struct {
	MountInfoSHA256 string
	MountSet        []string
	ReadOnly        map[string]bool
}

// workerInputs holds the mount and network observations captured before Landlock.
type workerInputs struct {
	Mounts     mountVerification
	Interfaces []string
}

func agentExpectedMounts() []string {
	return []string{rootMountPoint, attempt.ContainerAssetsDir}
}

func captureMountVerification(path string, expectedSet []string) (mountVerification, error) {
	if len(expectedSet) == 0 {
		return mountVerification{}, ErrStaleMountVerification
	}
	// #nosec G304 -- The path is the fixed procfs file or a test fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		return mountVerification{}, fmt.Errorf("%w: %w", ErrStaleMountVerification, err)
	}
	digest := sha256.Sum256(data)
	verification := mountVerification{
		MountInfoSHA256: hex.EncodeToString(digest[:]),
		MountSet:        slices.Clone(expectedSet),
		ReadOnly:        map[string]bool{},
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) <= mountInfoOptionsField {
			return mountVerification{}, ErrStaleMountVerification
		}
		mountPoint := fields[mountInfoPointField]
		if !strings.HasPrefix(mountPoint, "/") {
			return mountVerification{}, ErrStaleMountVerification
		}
		options := strings.Split(fields[mountInfoOptionsField], agentMountOptionSep)
		verification.ReadOnly[mountPoint] = slices.Contains(options, agentMountReadOnly)
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return mountVerification{}, fmt.Errorf("%w: %w", ErrStaleMountVerification, scanErr)
	}
	if err := verifyMountSet(verification, expectedSet); err != nil {
		return mountVerification{}, err
	}
	return verification, nil
}

func verifyMountSet(captured mountVerification, expectedSet []string) error {
	if len(expectedSet) == 0 || captured.MountInfoSHA256 == "" || len(captured.ReadOnly) == 0 ||
		!slices.Equal(captured.MountSet, expectedSet) {
		return ErrStaleMountVerification
	}
	for _, mount := range expectedSet {
		if _, ok := captured.ReadOnly[mount]; !ok {
			return ErrStaleMountVerification
		}
	}
	return nil
}

func readNetworkInterfaces(path string) ([]string, error) {
	// #nosec G304 -- The path is the fixed procfs file or a test fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < agentNetDevHeaderLines+1 {
		return nil, errors.New("net_dev_malformed")
	}
	var names []string
	for _, line := range lines[agentNetDevHeaderLines:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, _, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, errors.New("net_dev_malformed")
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, errors.New("net_dev_empty")
	}
	return names, nil
}

func networkReachableNonNetlink(interfaces []string, err error) bool {
	if err != nil || len(interfaces) == 0 {
		return true
	}
	for _, name := range interfaces {
		if name != agentLoopbackInterface {
			return true
		}
	}
	return false
}

func prepareWorkerIsolation(
	mountinfoPath, netDevPath string, expectedMounts []string, apply func() error,
) (workerInputs, error) {
	mounts, err := captureMountVerification(mountinfoPath, expectedMounts)
	if err != nil {
		return workerInputs{}, err
	}
	interfaces, err := readNetworkInterfaces(netDevPath)
	if err != nil {
		return workerInputs{}, err
	}
	if networkReachableNonNetlink(interfaces, nil) {
		return workerInputs{}, errWorkerNetworkReachable
	}
	if apply != nil {
		if applyErr := apply(); applyErr != nil {
			return workerInputs{}, applyErr
		}
	}
	if err := verifyMountSet(mounts, expectedMounts); err != nil {
		return workerInputs{}, err
	}
	return workerInputs{Mounts: mounts, Interfaces: interfaces}, nil
}

func (p agentCompletePaths) prepareAndConfine() (agentCompletePaths, agentConfinementFailure) {
	mountinfo := p.mountinfo
	if mountinfo == "" {
		mountinfo = agentMountInfoPath
	}
	netdev := p.netdev
	if netdev == "" {
		netdev = agentNetDevPath
	}
	expected := p.expectedMounts
	if len(expected) == 0 {
		expected = agentExpectedMounts()
	}
	if p.confine == nil {
		return p, agentConfinementLandlock
	}
	var (
		appliedABI int
		applyErr   error
	)
	inputs, err := prepareWorkerIsolation(mountinfo, netdev, expected, func() error {
		paths, pathErr := p.landlockPaths()
		if pathErr != nil {
			applyErr = pathErr
			return pathErr
		}
		appliedABI, applyErr = p.confine(paths, workerconfine.MinLandlockABI)
		return applyErr
	})
	if err != nil {
		switch {
		case applyErr != nil:
			return p, agentConfinementLandlock
		case errors.Is(err, ErrStaleMountVerification):
			return p, agentConfinementMounts
		default:
			return p, agentConfinementNetwork
		}
	}
	p.mounts = inputs.Mounts
	p.interfaces = inputs.Interfaces
	p.landlockABI = appliedABI
	return p, agentConfinementOK
}

func (p agentCompletePaths) landlockPaths() (workerconfine.Paths, error) {
	executable := p.executable
	if executable == "" {
		executable = attempt.ContainerExecutable
	}
	if !filepath.IsAbs(executable) {
		return workerconfine.Paths{}, errors.New("worker executable path is not absolute")
	}
	return workerconfine.Paths{
		ReadOnly:  []string{p.assets, executable},
		ReadWrite: []string{p.staging, attempt.ContainerScratchDir},
	}, nil
}

func agentConfinementReason(failure agentConfinementFailure, probe bool) string {
	switch failure {
	case agentConfinementMounts:
		if probe {
			return agentProbeRootWritable
		}
		return agentProbeAssetsInvalid
	case agentConfinementNetwork:
		return agentProbeNetworkReachable
	case agentConfinementLandlock:
		return agentProbeLandlockUnavailable
	default:
		return ""
	}
}

func workerSeccompProfileSHA256() string {
	return string(platform.SeccompProfileSHA256())
}
