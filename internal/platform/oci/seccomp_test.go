package oci_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
)

func writtenSeccompProfile(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if _, err = platform.WriteSeccompProfile(root); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, platform.SeccompProfileName))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type seccompArg struct {
	Index int    `json:"index"`
	Value uint64 `json:"value"`
	Op    string `json:"op"`
}

type seccompRule struct {
	Names  []string     `json:"names"`
	Action string       `json:"action"`
	Args   []seccompArg `json:"args"`
}

type seccompDocument struct {
	DefaultAction   string `json:"defaultAction"`
	DefaultErrnoRet uint   `json:"defaultErrnoRet"`
	ArchMap         []struct {
		Architecture     string   `json:"architecture"`
		SubArchitectures []string `json:"subArchitectures"`
	} `json:"archMap"`
	Architectures []string      `json:"architectures"`
	Syscalls      []seccompRule `json:"syscalls"`
}

func TestWorkerProfileIsAllowlistAndUnixOnlySocket(t *testing.T) {
	data := writtenSeccompProfile(t)
	sum := sha256.Sum256(data)
	if got := string(platform.SeccompProfileSHA256()); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("SeccompProfileSHA256 = %q, want embedded bytes digest", got)
	}
	var doc seccompDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("worker seccomp profile JSON: %v", err)
	}
	assertSeccompHeaderAndArchitectures(t, doc)
	allowed, socketRules := collectAllowedSeccompSyscalls(t, doc)
	if socketRules != 1 {
		t.Fatalf("socket allow rules = %d, want one conditional AF_UNIX rule", socketRules)
	}
	for _, want := range []string{"read", "write", "close", "exit", "exit_group", "connect"} {
		if !allowed[want] {
			t.Fatalf("profile lacks allowed syscall %q", want)
		}
	}
}

func assertSeccompHeaderAndArchitectures(t *testing.T, doc seccompDocument) {
	t.Helper()
	if doc.DefaultAction != "SCMP_ACT_ERRNO" || doc.DefaultErrnoRet != 1 {
		t.Fatalf("default = %q errno %d, want ERRNO with errno 1", doc.DefaultAction, doc.DefaultErrnoRet)
	}
	architectures := map[string]bool{}
	for _, arch := range doc.ArchMap {
		architectures[arch.Architecture] = true
		for _, sub := range arch.SubArchitectures {
			architectures[sub] = true
		}
	}
	for _, arch := range doc.Architectures {
		architectures[arch] = true
	}
	for _, want := range []string{"SCMP_ARCH_X86_64", "SCMP_ARCH_AARCH64"} {
		if !architectures[want] {
			t.Fatalf("architectures = %v, missing %s", architectures, want)
		}
	}
}

func collectAllowedSeccompSyscalls(t *testing.T, doc seccompDocument) (allowed map[string]bool, socketRules int) {
	t.Helper()
	forbidden := []string{
		"ptrace", "bpf", "mount", "keyctl", "unshare", "setns", "chroot", "pivot_root",
		"symlink", "symlinkat", "link", "linkat", "mknod", "mknodat",
	}
	allowed = map[string]bool{}
	for _, rule := range doc.Syscalls {
		if rule.Action != "SCMP_ACT_ALLOW" {
			continue
		}
		if slices.Contains(rule.Names, "socket") {
			socketRules++
			assertUnixOnlySocketRule(t, rule)
		}
		for _, name := range rule.Names {
			if slices.Contains(forbidden, name) {
				t.Fatalf("profile allows forbidden syscall %q", name)
			}
			allowed[name] = true
		}
	}
	return allowed, socketRules
}

func assertUnixOnlySocketRule(t *testing.T, rule seccompRule) {
	t.Helper()
	if len(rule.Args) != 1 {
		t.Fatalf("socket rule args = %+v, want one AF_UNIX comparison", rule.Args)
	}
	arg := rule.Args[0]
	if len(rule.Names) != 1 || arg.Index != 0 || arg.Value != 1 || arg.Op != "SCMP_CMP_EQ" {
		t.Fatalf("socket rule = %+v, want AF_UNIX (1) equality only", rule)
	}
}
