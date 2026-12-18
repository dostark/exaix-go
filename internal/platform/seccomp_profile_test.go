package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSeccompProfileStoredInPlatform(t *testing.T) {
	if SeccompProfileName != "seccomp.json" {
		t.Fatalf("profile name = %q, want seccomp.json", SeccompProfileName)
	}
	data := SeccompProfileBytes()
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	if got := string(SeccompProfileSHA256()); got != want {
		t.Fatalf("SeccompProfileSHA256 = %q, want %q", got, want)
	}
	if !strings.Contains(string(data), `"SCMP_ACT_ERRNO"`) || !strings.Contains(string(data), `"socket"`) {
		t.Fatalf("profile = %q, missing allowlist markers", data)
	}
	copyBytes := SeccompProfileBytes()
	copyBytes[0] = 'X'
	if slices.Equal(copyBytes, SeccompProfileBytes()) {
		t.Fatal("SeccompProfileBytes returned the shared embedding slice")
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
	if err != nil || string(written) != string(data) {
		t.Fatalf("written seccomp profile differs from embedded bytes: %v", err)
	}
	if _, err := WriteSeccompProfile(root); err == nil {
		t.Fatal("second WriteSeccompProfile replaced an existing profile")
	}
}
