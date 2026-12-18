package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func extractArchive(archivePath, destDir string) error {
	if err := os.MkdirAll(destDir, dirMode); err != nil {
		return err
	}
	file, err := os.Open(archivePath) // #nosec G304 -- The archive path is a verified cache path.
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = gzipReader.Close() }()
	root, err := os.OpenRoot(destDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	reader := tar.NewReader(gzipReader)
	seen := map[string]struct{}{}
	for {
		header, nextErr := reader.Next()
		if errors.Is(nextErr, io.EOF) {
			return nil
		}
		if nextErr != nil {
			return nextErr
		}
		if err := extractEntry(root, reader, header, seen); err != nil {
			return err
		}
	}
}

func extractEntry(root *os.Root, reader io.Reader, header *tar.Header,
	seen map[string]struct{},
) error {
	name, err := archiveEntryName(header)
	if err != nil {
		return err
	}
	if _, exists := seen[name]; exists {
		return fmt.Errorf("duplicate archive entry %q", name)
	}
	seen[name] = struct{}{}
	switch header.Typeflag {
	case tar.TypeDir:
		if err := root.MkdirAll(name, dirMode); err != nil {
			return err
		}
		return root.Chmod(name, dirMode)
	case tar.TypeReg:
		return extractRegularEntry(root, reader, header, name)
	default:
		return fmt.Errorf("archive entry %q is not a regular file or directory", name)
	}
}

func extractRegularEntry(root *os.Root, reader io.Reader, header *tar.Header,
	name string,
) error {
	if dir := path.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, dirMode); err != nil {
			return err
		}
	}
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveMode)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, reader)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written != header.Size {
		return fmt.Errorf("archive entry %q wrote %d bytes, want %d", name, written, header.Size)
	}
	return root.Chmod(name, archiveMode)
}

func archiveEntryName(header *tar.Header) (string, error) {
	raw := header.Name
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\\x00") || path.IsAbs(raw) {
		return "", fmt.Errorf("unsafe archive entry path %q", raw)
	}
	isDir := header.Typeflag == tar.TypeDir
	if isDir {
		raw = strings.TrimSuffix(raw, "/")
	} else if strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("unsafe archive file path %q", header.Name)
	}
	if raw == "" || raw == "." {
		return "", fmt.Errorf("unsafe archive entry path %q", header.Name)
	}
	for segment := range strings.SplitSeq(raw, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", fmt.Errorf("unsafe archive entry path %q", header.Name)
		}
	}
	return raw, nil
}

func verifyRegularArchiveLayout(dir string, expected []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != len(expected) {
		return fmt.Errorf("archive root has %d entries, want %d", len(entries), len(expected))
	}
	for _, entry := range entries {
		if !containsString(expected, entry.Name()) {
			return fmt.Errorf("unexpected archive root entry %q", entry.Name())
		}
	}
	for _, name := range expected {
		info, statErr := os.Lstat(filepath.Join(dir, name))
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %q is not a regular file", name)
		}
	}
	return nil
}

func verifyCorpusArchiveLayout(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	allowed := []string{"base", "cases", "MIGRATION.md"}
	if len(entries) != len(allowed) {
		return fmt.Errorf("corpus archive root has %d entries, want %d", len(entries), len(allowed))
	}
	for _, entry := range entries {
		if !containsString(allowed, entry.Name()) {
			return fmt.Errorf("unexpected corpus archive entry %q", entry.Name())
		}
	}
	for _, name := range allowed[:2] {
		info, statErr := os.Lstat(filepath.Join(dir, name))
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("corpus archive entry %q is not a directory", name)
		}
	}
	migrationInfo, migrationErr := os.Lstat(filepath.Join(dir, "MIGRATION.md"))
	if migrationErr != nil {
		return migrationErr
	}
	if !migrationInfo.Mode().IsRegular() || migrationInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("corpus archive entry MIGRATION.md is not a regular file")
	}
	return nil
}
