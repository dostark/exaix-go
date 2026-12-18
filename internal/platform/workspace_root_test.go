package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveWorkspaceRoot(t *testing.T) {
	base := t.TempDir()
	canonicalBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(base, "work")
	if err = os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Run("valid", func(t *testing.T) {
		checkWorkspaceRootValid(t, base, workDir, filepath.Join(canonicalBase, "work"))
	})
	t.Run("invalid", func(t *testing.T) { checkWorkspaceRootInvalid(t, base) })
	t.Run("unreadable", func(t *testing.T) { checkWorkspaceRootUnreadable(t, base) })
}

func checkWorkspaceRootValid(t *testing.T, base, workDir, want string) {
	t.Helper()
	got, err := ResolveWorkspaceRoot(base, "work")
	if err != nil || got != want {
		t.Fatalf("ResolveWorkspaceRoot(work) = %q, %v; want %q, nil", got, err, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	alias := filepath.Join(base, "alias")
	if err = os.Symlink(workDir, alias); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveWorkspaceRoot(base, "alias")
	if err != nil || got != want {
		t.Fatalf("ResolveWorkspaceRoot(alias) = %q, %v; want %q, nil", got, err, want)
	}
}

func checkWorkspaceRootInvalid(t *testing.T, base string) {
	t.Helper()
	filePath := filepath.Join(base, "plain.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		root string
		want error
	}{
		"empty":   {"", ErrWorkspaceRootInvalid},
		"missing": {"absent", ErrWorkspaceRootMissing},
		"file":    {filePath, ErrWorkspaceRootInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolveWorkspaceRoot(base, tc.root); !errors.Is(err, tc.want) {
				t.Fatalf("ResolveWorkspaceRoot(%q) = %v; want %v", tc.root, err, tc.want)
			}
		})
	}
}

func TestWorkspaceRootDigest(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "work")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	canonical, err := ResolveWorkspaceRoot(base, "work")
	if err != nil {
		t.Fatal(err)
	}
	digest, err := WorkspaceRootDigest(canonical)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(canonical))
	if string(digest) != hex.EncodeToString(sum[:]) {
		t.Fatalf("WorkspaceRootDigest(%q) = %q, want %q", canonical, digest, hex.EncodeToString(sum[:]))
	}
	alias := filepath.Join(base, "alias")
	if err = os.Symlink(root, alias); err == nil {
		viaAlias, resolveErr := ResolveWorkspaceRoot(base, "alias")
		if resolveErr != nil {
			t.Fatal(resolveErr)
		}
		aliasDigest, digestErr := WorkspaceRootDigest(viaAlias)
		if digestErr != nil || aliasDigest != digest {
			t.Fatalf("alias digest = %q, %v, want %q", aliasDigest, digestErr, digest)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "relative/work", "."} {
		if _, digestErr := WorkspaceRootDigest(invalid); !errors.Is(digestErr, ErrWorkspaceRootInvalid) {
			t.Fatalf("WorkspaceRootDigest(%q) error = %v, want ErrWorkspaceRootInvalid", invalid, digestErr)
		}
	}
}

func checkWorkspaceRootUnreadable(t *testing.T, base string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires an unprivileged user on a POSIX host")
	}
	locked := filepath.Join(base, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveWorkspaceRoot(base, locked); !errors.Is(err, ErrWorkspaceRootInvalid) {
		t.Fatalf("ResolveWorkspaceRoot(locked) = %v; want %v", err, ErrWorkspaceRootInvalid)
	}
}
