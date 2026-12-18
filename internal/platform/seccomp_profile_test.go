package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeccompProfileStoredInPlatform(t *testing.T) {
	if SeccompProfileName != "seccomp.json" {
		t.Fatalf("profile name = %q, want seccomp.json", SeccompProfileName)
	}
	sum := sha256.Sum256(seccompWorkerProfile)
	want := hex.EncodeToString(sum[:])
	if got := string(SeccompProfileSHA256()); got != want {
		t.Fatalf("SeccompProfileSHA256 = %q, want %q", got, want)
	}
	if !strings.Contains(string(seccompWorkerProfile), `"SCMP_ACT_ERRNO"`) ||
		!strings.Contains(string(seccompWorkerProfile), `"socket"`) {
		t.Fatalf("profile = %q, missing allowlist markers", seccompWorkerProfile)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	digest, err := WriteSeccompProfile(root)
	if err != nil {
		t.Fatalf("WriteSeccompProfile: %v", err)
	}
	if digest != SeccompProfileSHA256() {
		t.Fatalf("digest = %q, want %q", digest, SeccompProfileSHA256())
	}
	path := filepath.Join(dir, SeccompProfileName)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o444 {
		t.Fatalf("seccomp.json mode = %o, want 444", info.Mode().Perm())
	}
	written, err := os.ReadFile(path)
	if err != nil || string(written) != string(seccompWorkerProfile) {
		t.Fatalf("written seccomp profile differs from embedded bytes: %v", err)
	}
	if _, err := WriteSeccompProfile(root); err == nil {
		t.Fatal("second WriteSeccompProfile replaced an existing profile")
	}
}
