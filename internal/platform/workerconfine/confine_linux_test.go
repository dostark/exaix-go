//go:build linux

package workerconfine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const (
	confineChildEnv    = "EXA_WORKERCONFINE_TEST_CHILD"
	confineReadDirEnv  = "EXA_WORKERCONFINE_TEST_READ"
	confineWriteDirEnv = "EXA_WORKERCONFINE_TEST_WRITE"
	confineOutsideEnv  = "EXA_WORKERCONFINE_TEST_OUTSIDE"
	confineSkipMarker  = "SKIP_LANDLOCK: "
)

func TestApplyDeniesPathsOutsideRuleset(t *testing.T) {
	if os.Getenv(confineChildEnv) != "" {
		assertConfinedChild(t)
		return
	}
	base := t.TempDir()
	readRoot := filepath.Join(base, "read")
	writeRoot := filepath.Join(base, "write")
	outsideRoot := filepath.Join(base, "outside")
	for _, dir := range []string{readRoot, writeRoot, outsideRoot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(readRoot, "allowed.txt"), []byte("allowed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideRoot, "outside.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestApplyDeniesPathsOutsideRuleset$")
	cmd.Env = append(os.Environ(),
		confineChildEnv+"=1",
		confineReadDirEnv+"="+readRoot,
		confineWriteDirEnv+"="+writeRoot,
		confineOutsideEnv+"="+outsideRoot,
	)
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), confineSkipMarker) {
		t.Skip(string(out))
	}
	if err != nil {
		t.Fatalf("confine child: %v\n%s", err, out)
	}
}

func assertConfinedChild(t *testing.T) {
	t.Helper()
	readRoot := os.Getenv(confineReadDirEnv)
	writeRoot := os.Getenv(confineWriteDirEnv)
	outsideRoot := os.Getenv(confineOutsideEnv)
	abi, err := Apply(Paths{ReadOnly: []string{readRoot}, ReadWrite: []string{writeRoot}}, MinLandlockABI)
	if errors.Is(err, ErrUnsupported) {
		if _, writeErr := fmt.Fprintln(os.Stdout, confineSkipMarker+err.Error()); writeErr != nil {
			t.Fatalf("write skip marker: %v", writeErr)
		}
		return
	}
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if abi < MinLandlockABI {
		t.Fatalf("ABI = %d, want at least %d", abi, MinLandlockABI)
	}
	data, err := os.ReadFile(filepath.Join(readRoot, "allowed.txt"))
	if err != nil || string(data) != "allowed" {
		t.Fatalf("allowed read = %q, %v", data, err)
	}
	if _, err := os.ReadFile(filepath.Join(outsideRoot, "outside.txt")); !errors.Is(err, syscall.EACCES) {
		t.Fatalf("outside read error = %v, want EACCES", err)
	}
	if err := os.WriteFile(filepath.Join(writeRoot, "out.txt"), []byte("written"), 0o600); err != nil {
		t.Fatalf("write inside ReadWrite: %v", err)
	}
}

func TestApplyRefusesBelowMinimumABI(t *testing.T) {
	restricted := false
	abi, err := apply(
		Paths{ReadOnly: []string{"/tmp"}},
		MinLandlockABI,
		func() (int, error) { return 2, nil },
		func(Paths) error { restricted = true; return nil },
	)
	if abi != 2 || !errors.Is(err, ErrUnsupported) || restricted {
		t.Fatalf("apply = (%d, %v), restricted=%v; want ABI 2 refusal before restriction", abi, err, restricted)
	}
}
