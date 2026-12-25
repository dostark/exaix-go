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
	if !mountUnavailable(err) {
		t.Fatalf("mount tmpfs %s: %v", target, err)
	}
	if os.Getenv(mountNamespaceChildEnv) != "" {
		t.Skipf("mount tmpfs %s in user namespace is unavailable: %v", target, err)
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
	command := namespaceChildCommand(t, mountNamespaceChildEnv, syscall.CLONE_NEWNS)
	output, err := command.CombinedOutput()
	text := string(output)
	if err != nil {
		if mountUnavailable(err) {
			t.Skipf("creating a user namespace was refused: %v", err)
		}
		t.Fatalf("mount-crossing child: %v\n%s", err, output)
	}
	if reason := childSkipReason(text, t.Name()); reason != "" {
		t.Skipf("mount-crossing child: %s", reason)
	}
	if !strings.Contains(text, "mounted tmpfs in user namespace") ||
		!strings.Contains(text, "--- PASS: "+t.Name()) {
		t.Fatalf("mount-crossing child did not run the subtest:\n%s", text)
	}
}

// namespaceChildCommand runs the current test again as the root user of a new user namespace. It sets
// childEnv in the child and creates the further namespaces that flags names.
func namespaceChildCommand(t *testing.T, childEnv string, flags uintptr) *exec.Cmd {
	t.Helper()
	if usernsCloneDisabled() {
		t.Skipf("user namespaces are disabled: %s = 0", unprivilegedUsernsClone)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	command := exec.CommandContext(t.Context(), executable, "-test.run="+subtestPattern(t.Name()), "-test.v")
	command.Env = append(os.Environ(), childEnv+"=1")
	command.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER | flags,
		UidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0, HostID: os.Getuid(), Size: 1,
		}},
		GidMappings: []syscall.SysProcIDMap{{
			ContainerID: 0, HostID: os.Getgid(), Size: 1,
		}},
		GidMappingsEnableSetgroups: false,
	}
	return command
}

func mountUnavailable(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

func childSkipReason(output, testName string) string {
	if !strings.Contains(output, "--- SKIP: "+testName) {
		return ""
	}
	for line := range strings.SplitSeq(output, "\n") {
		if strings.Contains(line, "mount tmpfs") || strings.Contains(line, "user namespaces are disabled") {
			return strings.TrimSpace(line)
		}
	}
	return "mount-crossing child skipped"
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

func TestMountUnavailable(t *testing.T) {
	t.Parallel()
	for _, err := range []error{syscall.EPERM, syscall.EACCES} {
		if !mountUnavailable(err) {
			t.Errorf("mountUnavailable(%v) = false, want true", err)
		}
	}
	if mountUnavailable(syscall.EINVAL) {
		t.Error("mountUnavailable(EINVAL) = true, want false")
	}
}

func TestChildSkipReason(t *testing.T) {
	t.Parallel()
	output := "    mount tmpfs /tmp/x in user namespace is unavailable: permission denied\n" +
		"--- SKIP: TestExample/mount_crossing (0.00s)\n"
	if reason := childSkipReason(output, "TestExample/mount_crossing"); !strings.Contains(reason, "permission denied") {
		t.Fatalf("reason = %q, want permission denied", reason)
	}
	passingOutput := "--- PASS: TestExample/mount_crossing (0.00s)\n"
	if reason := childSkipReason(passingOutput, "TestExample/mount_crossing"); reason != "" {
		t.Fatalf("passing output returned skip reason %q", reason)
	}
}
