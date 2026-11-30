// Command lint downloads, verifies and runs the pinned golangci-lint binary.
//
// Boundary: tool. It downloads the pinned linter into a cache, verifies its digest and runs it.
package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	linterBinary = "golangci-lint"
	dirMode      = 0o750
	fileMode     = 0o755
)

type asset struct {
	Archive      string `json:"archive"`
	SHA256       string `json:"sha256"`
	BinarySHA256 string `json:"binary_sha256"`
}

type toolLock struct {
	Version   string           `json:"version"`
	Tag       string           `json:"tag"`
	BuiltWith string           `json:"built_with"`
	BaseURL   string           `json:"base_url"`
	Assets    map[string]asset `json:"assets"`
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "tools", "lint", "lock.json")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("tools/lint/lock.json not found")
		}
		dir = parent
	}
}

func loadLock(root string) (toolLock, error) {
	var lock toolLock
	// #nosec G304 -- The lock path is fixed under the repository root.
	data, err := os.ReadFile(filepath.Join(root, "tools", "lint", "lock.json"))
	if err != nil {
		return lock, err
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return lock, err
	}
	return lock, nil
}

func cacheBase() (string, error) {
	if base := os.Getenv("EXAIX_GO_LINT_CACHE"); base != "" {
		return base, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "exaix-go", linterBinary), nil
}

func hashFile(path string) (string, error) {
	// #nosec G304 -- The path is a verified lock or cache path.
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func download(url, path string) error {
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, response.Status)
	}
	// #nosec G304 -- The path is a temporary cache file.
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	_, err = io.Copy(file, response.Body)
	return err
}

func extract(archive, binary string) error {
	// #nosec G304 -- The archive path is a temporary cache file.
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = gzipReader.Close() }()
	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("golangci-lint binary not found in archive")
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg || filepath.Base(header.Name) != linterBinary {
			continue
		}
		// #nosec G304 -- The binary path is a temporary cache file.
		out, err := os.Create(binary)
		if err != nil {
			return err
		}
		// #nosec G110 -- The archive digest is verified before extraction.
		if _, err := io.Copy(out, reader); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
}

func ensure(base string, lock toolLock, selected asset) (string, error) {
	target := filepath.Join(base, lock.Version, runtime.GOOS+"-"+runtime.GOARCH, selected.SHA256[:16], linterBinary)
	if ok, err := cached(target, selected); ok || err != nil {
		return target, err
	}
	// #nosec G301 -- The cache directory must be traversable.
	if err := os.MkdirAll(filepath.Dir(target), dirMode); err != nil {
		return "", err
	}
	if err := install(target, lock, selected); err != nil {
		return "", err
	}
	return target, nil
}

func cached(target string, selected asset) (bool, error) {
	if _, err := os.Stat(target); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	hash, err := hashFile(target)
	if err != nil || hash != selected.BinarySHA256 {
		return false, fmt.Errorf("%s: cached binary digest mismatch", runtime.GOOS+"/"+runtime.GOARCH)
	}
	return true, nil
}

func temporary(dir, pattern string) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		return "", err
	}
	return name, nil
}

func verify(path, want, label string) error {
	hash, err := hashFile(path)
	if err != nil {
		return err
	}
	if hash != want {
		return fmt.Errorf("%s digest mismatch", label)
	}
	return nil
}

func install(target string, lock toolLock, selected asset) error {
	archive, err := temporary(filepath.Dir(target), "archive-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(archive) }()
	err = download(lock.BaseURL+"/"+selected.Archive, archive)
	if err != nil {
		return err
	}
	err = verify(archive, selected.SHA256, "archive")
	if err != nil {
		return err
	}
	binary, err := temporary(filepath.Dir(target), "binary-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(binary) }()
	if err := extract(archive, binary); err != nil {
		return err
	}
	if err := verify(binary, selected.BinarySHA256, "binary"); err != nil {
		return err
	}
	// #nosec G302 -- The binary must be executable.
	if err := os.Chmod(binary, fileMode); err != nil {
		return err
	}
	return os.Rename(binary, target)
}

func resolve() (toolLock, string, error) {
	root, err := repoRoot()
	if err != nil {
		return toolLock{}, "", err
	}
	lock, err := loadLock(root)
	if err != nil {
		return toolLock{}, "", err
	}
	selected, ok := lock.Assets[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return toolLock{}, "", fmt.Errorf("unsupported host %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	base, err := cacheBase()
	if err != nil {
		return toolLock{}, "", err
	}
	binary, err := ensure(base, lock, selected)
	return lock, binary, err
}

func printVersion() error {
	lock, binary, err := resolve()
	if err != nil {
		return err
	}
	// #nosec G204 -- The binary path comes from the verified lock.
	output, err := exec.CommandContext(context.Background(), binary, "--version").CombinedOutput()
	if err != nil {
		return err
	}
	text := strings.TrimSpace(string(output))
	if !strings.Contains(text, lock.Version) || !strings.Contains(text, lock.BuiltWith) {
		return fmt.Errorf("unexpected tool version: %s", text)
	}
	fmt.Println(text)
	return nil
}

// splitDir takes a leading -C <dir>, the directory the linter runs in, as the go command does.
func splitDir(args []string) (dir string, rest []string) {
	if len(args) >= 2 && args[0] == "-C" {
		return args[1], args[2:]
	}
	return "", args
}

func main() {
	dir, args := splitDir(os.Args[1:])
	if len(args) > 0 && args[0] == "version" {
		if err := printVersion(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	_, binary, err := resolve()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(args) == 0 {
		args = []string{"run"}
	}
	// #nosec G204,G702 -- The binary path comes from the verified tool lock.
	command := exec.CommandContext(context.Background(), binary, args...)
	command.Dir = dir
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		os.Exit(1)
	}
}
