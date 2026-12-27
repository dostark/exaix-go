//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"unsafe"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	// Package syscall has no name for this system call. Its number is the same on each architecture.
	sysFchmodat2 = 452
	// The values of linux/filter.h, linux/prctl.h and linux/seccomp.h.
	prSetNoNewPrivs   = 38
	prSetSeccomp      = 22
	seccompModeFilter = 2
	seccompRetAllow   = 0x7fff0000
	seccompRetErrno   = 0x00050000
)

// fileSystemCalls holds the system calls that the write tools can use to change a file.
//
//nolint:gochecknoglobals // Immutable test table.
var fileSystemCalls = map[string]uint32{
	"fchmod": syscall.SYS_FCHMOD, "fchmodat": syscall.SYS_FCHMODAT, "fchmodat2": sysFchmodat2,
	"fchown": syscall.SYS_FCHOWN, "fchownat": syscall.SYS_FCHOWNAT, "fdatasync": syscall.SYS_FDATASYNC,
	"fsync": syscall.SYS_FSYNC, "ftruncate": syscall.SYS_FTRUNCATE, "linkat": syscall.SYS_LINKAT,
	"mkdirat": syscall.SYS_MKDIRAT, "renameat": syscall.SYS_RENAMEAT, "sendfile": syscall.SYS_SENDFILE,
	"splice": syscall.SYS_SPLICE, "symlinkat": syscall.SYS_SYMLINKAT, "unlinkat": syscall.SYS_UNLINKAT,
	"utimensat": syscall.SYS_UTIMENSAT,
}

// TestFixWorkerWriteToolsRunUnderSeccompProfile runs the write tools on a thread that refuses each file system
// call that the worker profile does not permit. A fake container runtime applies no profile.
func TestFixWorkerWriteToolsRunUnderSeccompProfile(t *testing.T) {
	t.Parallel()
	refused := callsOutsideWorkerProfile(t)
	if !slices.Contains(refused, syscall.SYS_LINKAT) {
		t.Fatal("the profile permits linkat, so this test cannot show that the filter is active")
	}
	root, dir := toolWorkRoot(t)
	calls := []l0.ProviderToolCall{
		toolCallJSON(t, "write_file", `{"path":"new/deep/a.txt","content":"one"}`),
		toolCallJSON(t, "create_directory", `{"path":"made"}`),
		toolCallJSON(t, "copy_file", `{"source":"new/deep/a.txt","destination":"copy/a.txt"}`),
		toolCallJSON(t, "patch_file", `{"path":"new/deep/a.txt","search":"one","replace":"two"}`),
		toolCallJSON(t, "move_file", `{"from":"new/deep/a.txt","to":"moved/a.txt"}`),
		toolCallJSON(t, "delete_file", `{"path":"copy/a.txt"}`),
	}
	var filterErr, linkErr error
	results := make([]l0.ToolResult, len(calls))
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The goroutine ends with the lock, so the runtime ends this thread and its filter.
		runtime.LockOSThread()
		if filterErr = refuseSystemCalls(refused); filterErr != nil {
			return
		}
		linkErr = os.Link(filepath.Join(dir, "none"), filepath.Join(dir, "link"))
		for index, call := range calls {
			results[index] = executeCoreTool(t.Context(), newCoreToolExecutor(root), call)
		}
	}()
	<-done
	requireNoError(t, filterErr)
	if !os.IsPermission(linkErr) {
		t.Fatalf("link = %v, want the refusal of the filter", linkErr)
	}
	for index, result := range results {
		if !result.Success {
			t.Errorf("%s under the worker profile = %s", calls[index].Name, toolFailureText(t, result))
		}
	}
	requireFileContent(t, dir, "moved/a.txt", "two")
}

// callsOutsideWorkerProfile returns the file system calls that the worker profile does not permit.
func callsOutsideWorkerProfile(t *testing.T) []uint32 {
	t.Helper()
	root, dir := toolWorkRoot(t)
	_, err := platform.WriteSeccompProfile(root)
	requireNoError(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, platform.SeccompProfileName))
	requireNoError(t, err)
	var profile struct {
		Syscalls []struct {
			Names []string `json:"names"`
		} `json:"syscalls"`
	}
	requireNoError(t, json.Unmarshal(raw, &profile))
	permitted := map[string]bool{}
	for _, rule := range profile.Syscalls {
		for _, name := range rule.Names {
			permitted[name] = true
		}
	}
	var refused []uint32
	for name, number := range fileSystemCalls {
		if !permitted[name] {
			refused = append(refused, number)
		}
	}
	return refused
}

// refuseSystemCalls makes the calling thread refuse the system calls with EPERM, as the worker profile does.
func refuseSystemCalls(numbers []uint32) error {
	filter := make([]syscall.SockFilter, 0, 2*len(numbers)+2)
	filter = append(filter, syscall.SockFilter{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS})
	for _, number := range numbers {
		filter = append(filter,
			syscall.SockFilter{Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K, Jf: 1, K: number},
			syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: seccompRetErrno | uint32(syscall.EPERM)})
	}
	filter = append(filter, syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: seccompRetAllow})
	if _, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return errno
	}
	program := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	// #nosec G103 -- The kernel reads the filter program during this call only.
	_, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetSeccomp, seccompModeFilter,
		uintptr(unsafe.Pointer(&program)))
	if errno != 0 {
		return errno
	}
	return nil
}
