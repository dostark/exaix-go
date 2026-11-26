package platform_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	referenceDir     = "../core/l1/testdata/reference"
	inputFileName    = "exa.config.toml"
	configCasePrefix = "config-"
)

var _ interface {
	ReadConfigFile(context.Context, string) ([]byte, error)
} = (*platform.ConfigFileSource)(nil)

type fileKind int

const (
	kindRegular fileKind = iota
	kindDirectory
	kindSymlink
)

type seedFile struct {
	name string
	kind fileKind
	data []byte
	// target is the link target for a symlink.
	target string
}

// fakeConfigFiles is an in-memory reader with the same contract as the real source.
type fakeConfigFiles struct {
	files  map[string]seedFile
	closed bool
}

func newFake(seeds []seedFile) *fakeConfigFiles {
	files := make(map[string]seedFile, len(seeds))
	for _, seed := range seeds {
		files[seed.name] = seed
	}
	return &fakeConfigFiles{files: files}
}

func (f *fakeConfigFiles) ReadConfigFile(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.closed {
		return nil, &platform.ConfigReadError{Name: name, Kind: platform.ConfigReadClosed}
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return nil, &platform.ConfigReadError{Name: name, Kind: platform.ConfigReadInvalidName}
	}
	seed, found := f.files[name]
	switch {
	case !found:
		return nil, &platform.ConfigReadError{Name: name, Kind: platform.ConfigReadMissing}
	case seed.kind == kindSymlink:
		return nil, &platform.ConfigReadError{Name: name, Kind: platform.ConfigReadSymlink}
	case seed.kind != kindRegular:
		return nil, &platform.ConfigReadError{Name: name, Kind: platform.ConfigReadNotRegular}
	case len(seed.data) > schemas.MaxDocumentBytes:
		return nil, &platform.ConfigReadError{Name: name, Kind: platform.ConfigReadTooLarge}
	default:
		return bytes.Clone(seed.data), nil
	}
}

func (f *fakeConfigFiles) Close() error {
	f.closed = true
	return nil
}

type configReader interface {
	ReadConfigFile(context.Context, string) ([]byte, error)
	Close() error
}

func seedTree(t *testing.T, dir string, seeds []seedFile) {
	t.Helper()
	for _, seed := range seeds {
		path := filepath.Join(dir, seed.name)
		var err error
		switch seed.kind {
		case kindRegular:
			err = os.WriteFile(path, seed.data, 0o600)
		case kindDirectory:
			err = os.Mkdir(path, 0o700)
		case kindSymlink:
			err = os.Symlink(seed.target, path)
		}
		if err != nil {
			t.Fatalf("seed %q: %v", seed.name, err)
		}
	}
}

func readKind(err error) platform.ConfigReadKind {
	if readErr, ok := errors.AsType[*platform.ConfigReadError](err); ok {
		return readErr.Kind
	}
	return ""
}

type readCase struct {
	request    string
	closeFirst bool
	wantData   []byte
	wantKind   platform.ConfigReadKind
}

// checkRead runs one request against one reader and compares the bytes and the error category.
func checkRead(t *testing.T, label string, reader configReader, tt readCase) {
	t.Helper()
	if tt.closeFirst {
		if err := reader.Close(); err != nil {
			t.Fatalf("%s: close: %v", label, err)
		}
	}
	got, err := reader.ReadConfigFile(t.Context(), tt.request)
	if gotKind := readKind(err); gotKind != tt.wantKind {
		t.Fatalf("%s: error kind = %q (%v), want %q", label, gotKind, err, tt.wantKind)
	}
	if tt.wantKind == "" && !bytes.Equal(got, tt.wantData) {
		t.Errorf("%s: data differs from the expected bytes", label)
	}
	if tt.wantKind != "" && got != nil {
		t.Errorf("%s: a rejected read returned data", label)
	}
}

func TestScopedConfigSourceParity(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.toml")
	if err := os.WriteFile(outside, []byte("[system]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	valid := []byte("[system]\nlog_level = \"warn\"\n")
	atLimit := bytes.Repeat([]byte("a"), schemas.MaxDocumentBytes)
	overLimit := bytes.Repeat([]byte("a"), schemas.MaxDocumentBytes+1)
	regular := []seedFile{{name: inputFileName, data: valid}}
	tests := []struct {
		name  string
		seeds []seedFile
		readCase
	}{
		{"regular file", regular, readCase{request: inputFileName, wantData: valid}},
		{"empty file", []seedFile{{name: inputFileName}}, readCase{request: inputFileName, wantData: []byte{}}},
		{
			"exactly the decoder limit",
			[]seedFile{{name: inputFileName, data: atLimit}},
			readCase{request: inputFileName, wantData: atLimit},
		},
		{
			"one byte over the decoder limit",
			[]seedFile{{name: inputFileName, data: overLimit}},
			readCase{request: inputFileName, wantKind: platform.ConfigReadTooLarge},
		},
		{"missing file", nil, readCase{request: inputFileName, wantKind: platform.ConfigReadMissing}},
		{
			"directory",
			[]seedFile{{name: inputFileName, kind: kindDirectory}},
			readCase{request: inputFileName, wantKind: platform.ConfigReadNotRegular},
		},
		{
			"symlink to a file in the root",
			[]seedFile{{name: "real.toml", data: valid}, {name: inputFileName, kind: kindSymlink, target: "real.toml"}},
			readCase{request: inputFileName, wantKind: platform.ConfigReadSymlink},
		},
		{
			"symlink to a file outside the root",
			[]seedFile{{name: inputFileName, kind: kindSymlink, target: outside}},
			readCase{request: inputFileName, wantKind: platform.ConfigReadSymlink},
		},
		{"parent traversal", nil, readCase{request: "../exa.config.toml", wantKind: platform.ConfigReadInvalidName}},
		{"nested name", nil, readCase{request: "sub/exa.config.toml", wantKind: platform.ConfigReadInvalidName}},
		{"absolute name", nil, readCase{request: outside, wantKind: platform.ConfigReadInvalidName}},
		{"backslash name", nil, readCase{request: `sub\exa.config.toml`, wantKind: platform.ConfigReadInvalidName}},
		{"empty name", nil, readCase{request: "", wantKind: platform.ConfigReadInvalidName}},
		{"dot name", nil, readCase{request: ".", wantKind: platform.ConfigReadInvalidName}},
		{
			"expired reader", regular,
			readCase{request: inputFileName, closeFirst: true, wantKind: platform.ConfigReadClosed},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			seedTree(t, dir, tt.seeds)
			source, err := platform.OpenConfigFileSource(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = source.Close() })
			checkRead(t, "real", source, tt.readCase)
			checkRead(t, "fake", newFake(tt.seeds), tt.readCase)
		})
	}
}

type referenceCase struct {
	ID          string `json:"id"`
	InputSHA256 string `json:"input_sha256"`
}

func loadReferenceCases(t *testing.T) []referenceCase {
	t.Helper()
	var manifest struct {
		Cases []referenceCase `json:"cases"`
	}
	raw, err := os.ReadFile(filepath.Join(referenceDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	var cases []referenceCase
	for _, entry := range manifest.Cases {
		if strings.HasPrefix(entry.ID, configCasePrefix) {
			cases = append(cases, entry)
		}
	}
	if len(cases) == 0 {
		t.Fatal("the reference manifest lists no configuration case")
	}
	return cases
}

func readReferenceInput(t *testing.T, id string) []byte {
	t.Helper()
	source, err := platform.OpenConfigFileSource(filepath.Join(referenceDir, id))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	data, err := source.ReadConfigFile(t.Context(), inputFileName)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestScopedConfigSourceReadsPinnedReferenceCases(t *testing.T) {
	for _, entry := range loadReferenceCases(t) {
		t.Run(entry.ID, func(t *testing.T) {
			fromSource := readReferenceInput(t, entry.ID)
			fake := newFake([]seedFile{{name: inputFileName, data: fromSource}})
			fromFake, err := fake.ReadConfigFile(t.Context(), inputFileName)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(fromSource)
			if hex.EncodeToString(digest[:]) != entry.InputSHA256 {
				t.Errorf("source bytes do not match the pinned digest of %s", entry.ID)
			}
			if !bytes.Equal(fromSource, fromFake) {
				t.Errorf("source and fake return different bytes for %s", entry.ID)
			}
		})
	}
}

func TestConfigReadErrorNamesOnlyTheRelativeName(t *testing.T) {
	dir := t.TempDir()
	source, err := platform.OpenConfigFileSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	_, err = source.ReadConfigFile(t.Context(), inputFileName)
	if err == nil {
		t.Fatal("a missing file returned no error")
	}
	if strings.Contains(err.Error(), dir) {
		t.Errorf("error text %q carries the host directory", err.Error())
	}
	if !strings.Contains(err.Error(), inputFileName) {
		t.Errorf("error text %q omits the relative file name", err.Error())
	}
}

func TestConfigFileSourceHonorsCanceledContext(t *testing.T) {
	dir := t.TempDir()
	seedTree(t, dir, []seedFile{{name: inputFileName, data: []byte("[system]\n")}})
	source, err := platform.OpenConfigFileSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := source.ReadConfigFile(ctx, inputFileName); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestOpenConfigFileSourceRejectsUnusableRoots(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.toml")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, root := range map[string]string{
		"missing":   filepath.Join(dir, "absent"),
		"not a dir": file,
		"empty":     "",
	} {
		t.Run(name, func(t *testing.T) {
			source, err := platform.OpenConfigFileSource(root)
			if err == nil {
				_ = source.Close()
				t.Fatal("an unusable root opened")
			}
			if errors.Is(err, fs.ErrExist) {
				t.Fatalf("unexpected error class: %v", err)
			}
		})
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	source, err := platform.OpenConfigFileSource(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
