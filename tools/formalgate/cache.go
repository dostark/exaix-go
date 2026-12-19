package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	cacheEnv                      = "EXAIX_GO_FORMALGATE_CACHE"
	cacheDirName                  = "formalgate"
	cacheOwner                    = "exaix-go"
	archiveName                   = "archive.tar.gz"
	corpusArchiveName             = "corpus.tar.gz"
	binDirName                    = "bin"
	pluginDirName                 = "plugin"
	stagingPrefix                 = ".stage-"
	corpusTempPrefix              = "exaix-formalgate-corpus-"
	extractPrefix                 = "extract-"
	shaPrefixLength               = 16
	dirMode           os.FileMode = 0o750
	binaryMode        os.FileMode = 0o755
	archiveMode       os.FileMode = 0o644
	downloadTimeout               = 2 * time.Minute
	maxArchiveBytes   int64       = 16 << 20
)

type verifiedAssets struct {
	gateBin       string
	corpusBin     string
	pluginDLL     string
	corpusArchive string
}

func (w *wrapper) cacheBase() (string, error) {
	base := os.Getenv(cacheEnv)
	if base == "" {
		userCache, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(userCache, cacheOwner, cacheDirName)
	}
	return validateCacheBase(base)
}

func validateCacheBase(base string) (string, error) {
	clean, err := filepath.Abs(filepath.Clean(base))
	if err != nil {
		return "", err
	}
	if rejectErr := rejectSymlinkComponents(clean); rejectErr != nil {
		return "", rejectErr
	}
	// #nosec G703 -- The cache path is cleaned and checked for symlinks before use.
	info, err := os.Lstat(clean)
	if errors.Is(err, fs.ErrNotExist) {
		ancestor, ancestorErr := deepestExistingDir(clean)
		if ancestorErr != nil {
			return "", ancestorErr
		}
		resolved, resolveErr := filepath.EvalSymlinks(ancestor)
		if resolveErr != nil {
			return "", resolveErr
		}
		if resolved != ancestor {
			return "", fmt.Errorf("cache base canonical path %s differs from %s", resolved, ancestor)
		}
		return clean, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("cache base %s must be a plain directory", clean)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", err
	}
	if resolved != clean {
		return "", fmt.Errorf("cache base canonical path %s differs from %s", resolved, clean)
	}
	return clean, nil
}

func rejectSymlinkComponents(path string) error {
	clean := filepath.Clean(path)
	volume := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, volume)
	prefix := volume
	if strings.HasPrefix(rest, string(os.PathSeparator)) {
		prefix += string(os.PathSeparator)
		rest = strings.TrimPrefix(rest, string(os.PathSeparator))
	}
	for part := range strings.SplitSeq(rest, string(os.PathSeparator)) {
		if part == "" {
			continue
		}
		prefix = filepath.Join(prefix, part)
		// #nosec G703 -- Each path component is cleaned and checked for symlinks.
		info, err := os.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cache path contains symlink %s", prefix)
		}
	}
	return nil
}

func deepestExistingDir(path string) (string, error) {
	current := path
	for {
		// #nosec G703 -- The ancestor path comes from the validated cache path.
		info, err := os.Lstat(current)
		if err == nil {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("cache ancestor %s is not a plain directory", current)
			}
			return current, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		current = parent
	}
}

func selectedAsset(lock toolLock) (lockAsset, error) {
	host := runtime.GOOS + "/" + runtime.GOARCH
	asset, ok := lock.Assets[host]
	if !ok {
		return lockAsset{}, fmt.Errorf("unsupported or missing host asset %s", host)
	}
	return asset, nil
}

func (w *wrapper) ensureEntry(base, version, sha string, verify func(string) error,
	install func(string) error,
) (string, error) {
	if err := w.prepareCacheBase(base); err != nil {
		return "", err
	}
	entry := filepath.Join(base, version, sha[:shaPrefixLength])
	exists, err := w.reusableEntry(entry, verify)
	if err != nil {
		return "", err
	}
	if exists {
		return entry, nil
	}
	if err := w.installEntry(entry, install); err != nil {
		return "", err
	}
	return entry, nil
}

func (w *wrapper) prepareCacheBase(base string) error {
	if err := os.MkdirAll(base, dirMode); err != nil {
		return err
	}
	_, err := validateCacheBase(base)
	return err
}

func (w *wrapper) reusableEntry(entry string, verify func(string) error) (bool, error) {
	if err := rejectSymlinkComponents(entry); err != nil {
		return false, err
	}
	info, err := os.Lstat(entry)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, fmt.Errorf("cache entry %s is not a plain directory", entry)
	}
	if verifyErr := verify(entry); verifyErr != nil {
		return false, verifyErr
	}
	return true, nil
}

func (w *wrapper) installEntry(entry string, install func(string) error) error {
	parent := filepath.Dir(entry)
	if err := os.MkdirAll(parent, dirMode); err != nil {
		return err
	}
	if err := rejectSymlinkComponents(parent); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, stagingPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.Chmod(stage, dirMode); err != nil {
		return err
	}
	if err := install(stage); err != nil {
		return err
	}
	if err := rejectSymlinkComponents(stage); err != nil {
		return err
	}
	rename := w.rename
	if rename == nil {
		rename = os.Rename
	}
	return rename(stage, entry)
}

func (w *wrapper) ensureCLI(ctx context.Context, lock toolLock) (gateBin, corpusBin string, err error) {
	asset, err := selectedAsset(lock)
	if err != nil {
		return "", "", err
	}
	base, err := w.cacheBase()
	if err != nil {
		return "", "", err
	}
	entry, err := w.ensureEntry(base, lock.Version, asset.SHA256,
		func(entry string) error { return verifyCLIEntry(entry, asset) },
		func(stage string) error { return w.installCLI(ctx, lock, asset, stage) })
	if err != nil {
		return "", "", err
	}
	return filepath.Join(entry, binDirName, toolName), filepath.Join(entry, binDirName, corpusRunner), nil
}

func verifyCLIEntry(entry string, asset lockAsset) error {
	if err := requirePlainDir(entry); err != nil {
		return err
	}
	if err := verifyFileHash(filepath.Join(entry, archiveName), asset.SHA256, "CLI archive"); err != nil {
		return err
	}
	binDir := filepath.Join(entry, binDirName)
	if err := requirePlainDir(binDir); err != nil {
		return err
	}
	for _, name := range []string{toolName, corpusRunner} {
		if err := verifyFileHash(filepath.Join(binDir, name), asset.Binaries[name], name); err != nil {
			return err
		}
	}
	return nil
}

func (w *wrapper) installCLI(ctx context.Context, lock toolLock, asset lockAsset, stage string) error {
	archive := filepath.Join(stage, archiveName)
	if err := w.download(ctx, lock.BaseURL+"/"+asset.Archive, archive); err != nil {
		return err
	}
	if err := verifyFileHash(archive, asset.SHA256, "CLI archive"); err != nil {
		return err
	}
	extractDir, err := os.MkdirTemp(stage, extractPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(extractDir) }()
	if err := extractArchive(archive, extractDir); err != nil {
		return err
	}
	if err := verifyRegularArchiveLayout(extractDir, []string{toolName, corpusRunner}); err != nil {
		return err
	}
	binDir := filepath.Join(stage, binDirName)
	if err := os.Mkdir(binDir, dirMode); err != nil {
		return err
	}
	for _, name := range []string{toolName, corpusRunner} {
		source := filepath.Join(extractDir, name)
		if err := verifyFileHash(source, asset.Binaries[name], name); err != nil {
			return err
		}
		if err := os.Chmod(source, binaryMode); err != nil {
			return err
		}
		if err := os.Rename(source, filepath.Join(binDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (w *wrapper) ensurePlugin(ctx context.Context, lock toolLock) (string, error) {
	base, err := w.cacheBase()
	if err != nil {
		return "", err
	}
	entry, err := w.ensureEntry(base, lock.Version, lock.Plugin.SHA256,
		func(entry string) error { return verifyPluginEntry(entry, lock.Plugin) },
		func(stage string) error { return w.installPlugin(ctx, lock, stage) })
	if err != nil {
		return "", err
	}
	return filepath.Join(entry, pluginDirName, pluginFileName), nil
}

func verifyPluginEntry(entry string, plugin lockPlugin) error {
	if err := requirePlainDir(entry); err != nil {
		return err
	}
	if err := verifyFileHash(filepath.Join(entry, archiveName), plugin.SHA256, "plugin archive"); err != nil {
		return err
	}
	pluginDir := filepath.Join(entry, pluginDirName)
	if err := requirePlainDir(pluginDir); err != nil {
		return err
	}
	return verifyFileHash(filepath.Join(pluginDir, pluginFileName), plugin.DLLSHA256, "plugin DLL")
}

func (w *wrapper) installPlugin(ctx context.Context, lock toolLock, stage string) error {
	archive := filepath.Join(stage, archiveName)
	if err := w.download(ctx, lock.BaseURL+"/"+lock.Plugin.Archive, archive); err != nil {
		return err
	}
	if err := verifyFileHash(archive, lock.Plugin.SHA256, "plugin archive"); err != nil {
		return err
	}
	extractDir, err := os.MkdirTemp(stage, extractPrefix)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(extractDir) }()
	if err := extractArchive(archive, extractDir); err != nil {
		return err
	}
	if err := verifyRegularArchiveLayout(extractDir, []string{pluginFileName}); err != nil {
		return err
	}
	source := filepath.Join(extractDir, pluginFileName)
	if err := verifyFileHash(source, lock.Plugin.DLLSHA256, "plugin DLL"); err != nil {
		return err
	}
	pluginDir := filepath.Join(stage, pluginDirName)
	if err := os.Mkdir(pluginDir, dirMode); err != nil {
		return err
	}
	return os.Rename(source, filepath.Join(pluginDir, pluginFileName))
}

func (w *wrapper) ensureCorpus(ctx context.Context, lock toolLock) (string, error) {
	base, err := w.cacheBase()
	if err != nil {
		return "", err
	}
	entry, err := w.ensureEntry(base, lock.Version, lock.Corpus.SHA256,
		func(entry string) error {
			if dirErr := requirePlainDir(entry); dirErr != nil {
				return dirErr
			}
			return verifyFileHash(filepath.Join(entry, corpusArchiveName), lock.Corpus.SHA256, "corpus archive")
		},
		func(stage string) error { return w.installCorpus(ctx, lock, stage) })
	if err != nil {
		return "", err
	}
	return filepath.Join(entry, corpusArchiveName), nil
}

func (w *wrapper) installCorpus(ctx context.Context, lock toolLock, stage string) error {
	archive := filepath.Join(stage, corpusArchiveName)
	if err := w.download(ctx, lock.BaseURL+"/"+lock.Corpus.Archive, archive); err != nil {
		return err
	}
	return verifyFileHash(archive, lock.Corpus.SHA256, "corpus archive")
}

func (w *wrapper) ensurePluginAndCLI(ctx context.Context, lock toolLock) (verifiedAssets, error) {
	gateBin, corpusBin, err := w.ensureCLI(ctx, lock)
	if err != nil {
		return verifiedAssets{}, err
	}
	pluginDLL, err := w.ensurePlugin(ctx, lock)
	if err != nil {
		return verifiedAssets{}, err
	}
	return verifiedAssets{gateBin: gateBin, corpusBin: corpusBin, pluginDLL: pluginDLL}, nil
}

func (w *wrapper) ensureAllAssets(ctx context.Context, lock toolLock) (verifiedAssets, error) {
	assets, err := w.ensurePluginAndCLI(ctx, lock)
	if err != nil {
		return verifiedAssets{}, err
	}
	corpusArchive, err := w.ensureCorpus(ctx, lock)
	if err != nil {
		return verifiedAssets{}, err
	}
	assets.corpusArchive = corpusArchive
	return assets, nil
}

func (w *wrapper) download(ctx context.Context, rawURL, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return err
	}
	client := w.client
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", rawURL, response.Status)
	}
	if response.ContentLength > maxArchiveBytes {
		return fmt.Errorf("download %s: content length %d exceeds %d bytes",
			rawURL, response.ContentLength, maxArchiveBytes)
	}
	return writeBoundedArchive(dest, response.Body)
}

func writeBoundedArchive(dest string, body io.Reader) error {
	openFlags := os.O_CREATE | os.O_EXCL | os.O_WRONLY
	file, err := os.OpenFile(dest, openFlags, archiveMode) // #nosec G304 -- Staging cache file.
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(file, io.LimitReader(body, maxArchiveBytes+1))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(dest)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dest)
		return closeErr
	}
	if written > maxArchiveBytes {
		_ = os.Remove(dest)
		return fmt.Errorf("download body exceeds %d bytes", maxArchiveBytes)
	}
	return nil
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- The path is a verified cache path.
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

func verifyFileHash(path, want, label string) error {
	if _, err := requireRegularFile(path); err != nil {
		return err
	}
	got, err := hashFile(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s digest mismatch", label)
	}
	return nil
}

func requirePlainDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a plain directory", path)
	}
	return nil
}

func requireRegularFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return info, nil
}
