//go:build linux

package main

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

const (
	mountNamespaceChildEnv  = "EXAIX_TEST_MOUNT_NAMESPACE_CHILD"
	unprivilegedUsernsClone = "/proc/sys/kernel/unprivileged_userns_clone"
)

func mountForBrokerTest(t *testing.T, target string) (func(), bool) {
	t.Helper()
	cleanup, err := mountTmpfs(t, target)
	if err != nil {
		return nil, false
	}
	return cleanup, true
}

// mountBrokerCrossing mounts a tmpfs on target for a mount-crossing test. When the direct mount
// returns EPERM it re-executes the current subtest inside an unprivileged user and mount
// namespace. It returns false when the subtest already ran in the child.
func mountBrokerCrossing(t *testing.T, target string) (func(), bool) {
	t.Helper()
	cleanup, err := mountTmpfs(t, target)
	if err == nil {
		if os.Getenv(mountNamespaceChildEnv) != "" {
			t.Logf("mounted tmpfs in user namespace")
		}
		return cleanup, true
	}
	if !errors.Is(err, syscall.EPERM) {
		t.Fatalf("mount tmpfs %s: %v", target, err)
	}
	if os.Getenv(mountNamespaceChildEnv) != "" {
		t.Fatalf("mount tmpfs %s in user namespace: %v", target, err)
	}
	reexecSubtestInMountNamespace(t)
	return nil, false
}

func mountTmpfs(t *testing.T, target string) (func(), error) {
	t.Helper()
	if err := syscall.Mount("tmpfs", target, "tmpfs", 0, ""); err != nil {
		return nil, err
	}
	return func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Logf("unmount %s: %v", target, err)
		}
	}, nil
}

func reexecSubtestInMountNamespace(t *testing.T) {
	t.Helper()
	if usernsCloneDisabled() {
		t.Skipf("user namespaces are disabled: %s = 0", unprivilegedUsernsClone)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	command := exec.CommandContext(t.Context(), executable, "-test.run="+subtestPattern(t.Name()), "-test.v")
	command.Env = append(os.Environ(), mountNamespaceChildEnv+"=1")
	command.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0, HostID: os.Getuid(), Size: 1,
		}},
		GidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0, HostID: os.Getgid(), Size: 1,
		}},
		GidMappingsEnableSetgroups: false,
	}
	output, err := command.CombinedOutput()
	if err != nil {
		if errors.Is(err, syscall.EPERM) {
			t.Skipf("creating a user namespace was refused: %v", err)
		}
		t.Fatalf("mount-crossing child: %v\n%s", err, output)
	}
	text := string(output)
	if !strings.Contains(text, "mounted tmpfs in user namespace") ||
		!strings.Contains(text, "--- PASS: "+t.Name()) {
		t.Fatalf("mount-crossing child did not run the subtest:\n%s", text)
	}
}

func usernsCloneDisabled() bool {
	data, err := os.ReadFile(unprivilegedUsernsClone)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(data)) == "0"
}

func subtestPattern(name string) string {
	parts := strings.Split(name, "/")
	for index, part := range parts {
		parts[index] = "^" + regexp.QuoteMeta(part) + "$"
	}
	return strings.Join(parts, "/")
}
