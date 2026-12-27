//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	// The values of linux/filter.h, linux/prctl.h and linux/seccomp.h.
	prSetNoNewPrivs   = 38
	prSetSeccomp      = 22
	seccompModeFilter = 2
	seccompRetAllow   = 0x7fff0000
	seccompRetErrno   = 0x00050000
)

// profileCalls returns the numbers of the profile calls that the Go runtime and the tools can make here. A profile
// call without a number stays refused, so the filter permits at most what the profile permits.
func profileCalls() map[string]uint32 {
	calls := map[string]uint32{
		"brk": syscall.SYS_BRK, "clock_gettime": syscall.SYS_CLOCK_GETTIME, "clone": syscall.SYS_CLONE,
		"close": syscall.SYS_CLOSE, "epoll_create1": syscall.SYS_EPOLL_CREATE1, "epoll_ctl": syscall.SYS_EPOLL_CTL,
		"epoll_pwait": syscall.SYS_EPOLL_PWAIT, "eventfd2": syscall.SYS_EVENTFD2, "exit": syscall.SYS_EXIT,
		"exit_group": syscall.SYS_EXIT_GROUP, "faccessat": syscall.SYS_FACCESSAT, "fchmod": syscall.SYS_FCHMOD,
		"fcntl": syscall.SYS_FCNTL, "fstat": syscall.SYS_FSTAT, "fsync": syscall.SYS_FSYNC, "futex": syscall.SYS_FUTEX,
		"getcwd": syscall.SYS_GETCWD, "getdents64": syscall.SYS_GETDENTS64, "geteuid": syscall.SYS_GETEUID,
		"getpid": syscall.SYS_GETPID, "gettid": syscall.SYS_GETTID, "kill": syscall.SYS_KILL,
		"madvise": syscall.SYS_MADVISE, "mincore": syscall.SYS_MINCORE, "mkdirat": syscall.SYS_MKDIRAT,
		"mmap": syscall.SYS_MMAP, "mprotect": syscall.SYS_MPROTECT, "munmap": syscall.SYS_MUNMAP,
		"nanosleep": syscall.SYS_NANOSLEEP, "openat": syscall.SYS_OPENAT, "pipe2": syscall.SYS_PIPE2,
		"prctl": syscall.SYS_PRCTL, "pread64": syscall.SYS_PREAD64, "pwrite64": syscall.SYS_PWRITE64,
		"read": syscall.SYS_READ, "readlinkat": syscall.SYS_READLINKAT, "renameat": syscall.SYS_RENAMEAT,
		"rt_sigaction": syscall.SYS_RT_SIGACTION, "rt_sigprocmask": syscall.SYS_RT_SIGPROCMASK,
		"rt_sigreturn": syscall.SYS_RT_SIGRETURN, "sched_getaffinity": syscall.SYS_SCHED_GETAFFINITY,
		"sched_yield": syscall.SYS_SCHED_YIELD, "set_robust_list": syscall.SYS_SET_ROBUST_LIST,
		"sigaltstack": syscall.SYS_SIGALTSTACK, "tgkill": syscall.SYS_TGKILL,
		"timer_create": syscall.SYS_TIMER_CREATE, "timer_delete": syscall.SYS_TIMER_DELETE,
		"timer_settime": syscall.SYS_TIMER_SETTIME, "unlinkat": syscall.SYS_UNLINKAT, "write": syscall.SYS_WRITE,
	}
	// Package syscall has no name for these calls on each architecture.
	switch runtime.GOARCH {
	case "amd64":
		calls["newfstatat"], calls["getrandom"], calls["statx"] = 262, 318, 332
	case "arm64":
		calls["newfstatat"], calls["getrandom"], calls["statx"] = 79, 278, 291
	}
	return calls
}

// TestFixWorkerWriteToolsRunUnderSeccompProfile runs the ten tools on a thread that refuses each system call
// outside the worker profile. A fake container runtime applies no profile.
func TestFixWorkerWriteToolsRunUnderSeccompProfile(t *testing.T) {
	t.Parallel()
	permitted := permittedProfileCalls(t)
	root, dir := toolWorkRoot(t)
	calls := []l0.ProviderToolCall{
		toolCallJSON(t, "write_file", `{"path":"new/deep/a.txt","content":"one"}`),
		toolCallJSON(t, "create_directory", `{"path":"made"}`),
		toolCallJSON(t, "read_file", `{"path":"new/deep/a.txt"}`),
		toolCallJSON(t, "list_directory", `{"path":"new"}`),
		toolCallJSON(t, "search_files", `{"pattern":"**/*.txt"}`),
		toolCallJSON(t, "search_text", `{"pattern":"one"}`),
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
		if filterErr = permitOnlySystemCalls(permitted); filterErr != nil {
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

// permittedProfileCalls returns the numbers of the calls that the worker profile permits without a condition.
func permittedProfileCalls(t *testing.T) []uint32 {
	t.Helper()
	root, dir := toolWorkRoot(t)
	_, err := platform.WriteSeccompProfile(root)
	requireNoError(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, platform.SeccompProfileName))
	requireNoError(t, err)
	var profile struct {
		Syscalls []struct {
			Names []string          `json:"names"`
			Args  []json.RawMessage `json:"args"`
		} `json:"syscalls"`
	}
	requireNoError(t, json.Unmarshal(raw, &profile))
	numbers := profileCalls()
	var permitted []uint32
	for _, rule := range profile.Syscalls {
		for _, name := range rule.Names {
			if number, ok := numbers[name]; ok && len(rule.Args) == 0 {
				permitted = append(permitted, number)
			}
		}
	}
	return permitted
}

// permitOnlySystemCalls makes the calling thread refuse every other system call with EPERM, as the worker
// profile does.
func permitOnlySystemCalls(numbers []uint32) error {
	filter := make([]syscall.SockFilter, 0, 2*len(numbers)+2)
	filter = append(filter, syscall.SockFilter{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS})
	for _, number := range numbers {
		filter = append(filter,
			syscall.SockFilter{Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K, Jf: 1, K: number},
			syscall.SockFilter{Code: syscall.BPF_RET | syscall.BPF_K, K: seccompRetAllow})
	}
	filter = append(filter, syscall.SockFilter{
		Code: syscall.BPF_RET | syscall.BPF_K, K: seccompRetErrno | uint32(syscall.EPERM),
	})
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
