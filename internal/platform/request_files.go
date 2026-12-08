package platform

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

var (
	// ErrRequestNameOccupied reports an existing request filename that no-replace publication refuses.
	ErrRequestNameOccupied = errors.New("request_name_occupied")
	// ErrRequestInputInvalid reports a missing, symlinked or non-regular input file.
	ErrRequestInputInvalid = errors.New("request_input_invalid")
	// ErrRequestFileTooLarge reports an input or publication over the configured byte bound.
	ErrRequestFileTooLarge = errors.New("request_file_too_large")
)

const (
	requestTempPrefix = ".publish-"
	requestTempBytes  = 8
	requestFileMode   = 0o600
)

// ReadBoundedInputFile reads one regular input file within limit bytes.
func ReadBoundedInputFile(path string, limit int) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, ErrRequestInputInvalid
	}
	if info.Size() > int64(limit) {
		return nil, ErrRequestFileTooLarge
	}
	file, err := os.Open(path) // #nosec G304 -- the caller selects the operator input file.
	if err != nil {
		return nil, ErrRequestInputInvalid
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, ErrRequestInputInvalid
	}
	if len(data) > limit {
		return nil, ErrRequestFileTooLarge
	}
	return data, nil
}

// WriteRequestFileNoReplace publishes one regular file below dir without replacing an existing name.
func WriteRequestFileNoReplace(dir, name string, data []byte) error {
	info, err := os.Lstat(dir)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return ErrRequestInputInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrRequestInputInvalid
	}
	defer func() { _ = root.Close() }()
	temp, err := requestTempName()
	if err != nil {
		return ErrRequestInputInvalid
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, requestFileMode)
	if err != nil {
		return ErrRequestInputInvalid
	}
	writeErr := writeAndSync(file, data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(temp)
		return ErrRequestInputInvalid
	}
	if linkErr := root.Link(temp, name); linkErr != nil {
		_ = root.Remove(temp)
		if errors.Is(linkErr, fs.ErrExist) {
			return ErrRequestNameOccupied
		}
		return ErrRequestInputInvalid
	}
	return root.Remove(temp)
}

func writeAndSync(file *os.File, data []byte) error {
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}

func requestTempName() (string, error) {
	raw := make([]byte, requestTempBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return requestTempPrefix + hex.EncodeToString(raw), nil
}

// RequestPath returns the absolute path of one name below a request directory.
func RequestPath(dir, name string) string {
	return filepath.Join(dir, name)
}
