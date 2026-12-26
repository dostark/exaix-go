package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

var (
	// ErrRequestNameOccupied reports an existing request filename that no-replace publication refuses.
	ErrRequestNameOccupied = errors.New("request_name_occupied")
	// ErrRequestInputInvalid reports a missing, symlinked or non-regular input file.
	ErrRequestInputInvalid = errors.New("request_input_invalid")
	// ErrRequestFileTooLarge reports an input or publication over the configured byte bound.
	ErrRequestFileTooLarge = errors.New("request_file_too_large")
	// ErrRequestChanged reports a request file whose digest differs from the expected one.
	ErrRequestChanged = errors.New("request_changed")
	// ErrRequestWriteFailed reports a replacement whose temporary file, sync or rename failed.
	ErrRequestWriteFailed = errors.New("request_write_failed")
)

const (
	requestTempPrefix = ".publish-"
	requestFileMode   = 0o600
)

// ReadBoundedInputFile reads one regular input file within limit bytes.
func ReadBoundedInputFile(path string, limit int) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, ErrRequestInputInvalid
	}
	defer func() { _ = root.Close() }()
	data, err := ReadBoundedRequestFile(context.Background(), root, filepath.Base(path), limit)
	var readErr *FileReadError
	if errors.As(err, &readErr) && readErr.Kind == FileReadTooLarge {
		return nil, ErrRequestFileTooLarge
	}
	if err != nil {
		return nil, ErrRequestInputInvalid
	}
	return data, nil
}

// ReadBoundedRequestFile reads one regular file from a verified request directory.
func ReadBoundedRequestFile(ctx context.Context, root *os.Root, name string, limit int) ([]byte, error) {
	files := rootFiles{root: root}
	data, err := files.readFile(ctx, name, limit)
	return data, err
}

// WriteRequestFileNoReplace publishes one regular file in the verified directory.
func WriteRequestFileNoReplace(root *os.Root, name string, data []byte) error {
	if _, ok := (&rootFiles{}).components(name); !ok {
		return ErrRequestInputInvalid
	}
	temp, err := WriteRootTempFile(root, "", requestTempPrefix, requestFileMode, data)
	if err != nil {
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

// ReplaceRequestFile replaces one regular request file atomically when its current digest equals expected.
// The new bytes go to a temporary file in the same root, which is renamed over the name.
func ReplaceRequestFile(ctx context.Context, root *os.Root, name string, data []byte, expected leaf.Digest) error {
	if len(data) > schemas.MaxDocumentBytes {
		return ErrRequestFileTooLarge
	}
	if _, ok := (&rootFiles{}).components(name); !ok {
		return ErrRequestInputInvalid
	}
	current, err := ReadBoundedRequestFile(ctx, root, name, schemas.MaxDocumentBytes)
	if err != nil {
		return ErrRequestInputInvalid
	}
	sum := sha256.Sum256(current)
	if leaf.Digest(hex.EncodeToString(sum[:])) != expected {
		return ErrRequestChanged
	}
	if err := WriteRootFileAtomic(root, "", name, requestTempPrefix, requestFileMode, data, false); err != nil {
		return ErrRequestWriteFailed
	}
	return nil
}
