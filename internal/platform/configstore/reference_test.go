package configstore

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	oracleSuite      = "solo-config-storage-reads-v1"
	oracleRevision   = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	oracleLock       = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	oracleGeneration = "a2ffeede821c0f7aa9bc13405db600a0c382d92034ef27e2e64ac4ff65a93e4d"
	oracleVersion    = 1
	oracleManifest   = "manifest.json"
	oracleCaseFile   = "cases.json"
	oracleFileMax    = 8 << 20
	encodingOffset   = 56
	encodingEnd      = 60
	encodingUTF8     = 1
	encodingUTF16LE  = 2
	encodingUTF16BE  = 3
	sqliteHeader     = "SQLite format 3\x00"
)

type oracleManifestData struct {
	Version    int               `json:"schema_version"`
	Suite      string            `json:"suite"`
	Revision   string            `json:"reference_revision"`
	Lock       string            `json:"lockfile_sha256"`
	Files      map[string]string `json:"files"`
	Generation string            `json:"generation"`
}

type filePresence struct {
	Startup bool `json:"startup"`
	Store   bool `json:"store"`
}

type oracleCommand struct {
	Argv     []string     `json:"argv"`
	Stdout   string       `json:"stdout"`
	Stderr   string       `json:"stderr"`
	ExitCode int          `json:"exit_code"`
	Before   filePresence `json:"before"`
	After    filePresence `json:"after"`
}

type oracleTable struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
}

type oracleRow struct {
	ID        int     `json:"id"`
	Key       string  `json:"key,omitzero"`
	Value     *string `json:"value"`
	Source    string  `json:"source"`
	SwapClass string  `json:"swap_class"`
	CreatedAt string  `json:"created_at"`
}

type oracleResult struct {
	Value    *int   `json:"value"`
	Limit    *int   `json:"limit"`
	Table    string `json:"table"`
	ExitCode int    `json:"exit_code"`
	Stderr   string `json:"stderr"`
}

type oracleCase struct {
	ID       string          `json:"id"`
	Key      string          `json:"key"`
	File     *string         `json:"file"`
	Encoding *string         `json:"encoding"`
	Tables   []oracleTable   `json:"tables"`
	Rows     []oracleRow     `json:"rows"`
	Commands []oracleCommand `json:"commands"`
	Go       struct {
		Get     *oracleResult `json:"get"`
		History *oracleResult `json:"history"`
	} `json:"go"`
	Decisions []string `json:"decisions"`
}

func TestConfigReferenceMatchesPinnedCases(t *testing.T) {
	t.Parallel()
	cases, err := verifyConfigReference(oracleDir())
	if err != nil {
		t.Fatal(err)
	}
	specs := oracleSpecs()
	for index, item := range cases {
		t.Run(item.ID, func(t *testing.T) {
			t.Parallel()
			checkOracleValues(t, item, specs[index])
		})
	}
}

func oracleDir() string {
	return filepath.Join("testdata", "reference")
}

func oracleFiles() []string {
	names := []string{oracleManifest, oracleCaseFile}
	for _, item := range oracleSpecs() {
		if item.encoding != "" {
			names = append(names, item.id+".db")
		}
	}
	slices.Sort(names)
	return names
}

func verifyConfigReference(dir string) ([]oracleCase, error) {
	files, err := readOracleFiles(dir)
	if err != nil {
		return nil, err
	}
	if err := verifyOracleManifest(files); err != nil {
		return nil, err
	}
	var cases []oracleCase
	if err := json.Unmarshal(files[oracleCaseFile], &cases, json.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	return cases, verifyOracleCases(files, cases)
}

func verifyOracleManifest(files map[string][]byte) error {
	var manifest oracleManifestData
	if err := json.Unmarshal(files[oracleManifest], &manifest, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if manifest.Version != oracleVersion || manifest.Suite != oracleSuite ||
		manifest.Revision != oracleRevision || manifest.Lock != oracleLock {
		return errors.New("config reference provenance differs")
	}
	if len(manifest.Files) != len(files)-1 {
		return errors.New("config reference manifest file set differs")
	}
	var generation strings.Builder
	for _, name := range oracleFiles() {
		if name == oracleManifest {
			continue
		}
		digest := oracleDigest(files[name])
		if manifest.Files[name] != digest {
			return fmt.Errorf("config reference payload digest differs: %s", name)
		}
		fmt.Fprintf(&generation, "%s\t%s\n", name, digest)
	}
	if oracleDigest([]byte(generation.String())) != manifest.Generation || manifest.Generation != oracleGeneration {
		return errors.New("config reference generation differs from its pin")
	}
	return nil
}

func oracleDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func readOracleFiles(dir string) (map[string][]byte, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("config reference root is not a real directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	names := oracleFiles()
	if len(entries) != len(names) {
		return nil, errors.New("config reference file set differs")
	}
	files := make(map[string][]byte, len(names))
	for index, entry := range entries {
		if entry.Name() != names[index] || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("config reference file set differs at %q", entry.Name())
		}
		data, readErr := readOracleFile(root, entry.Name())
		if readErr != nil {
			return nil, readErr
		}
		files[entry.Name()] = data
	}
	return files, nil
}

func readOracleFile(root *os.Root, name string) ([]byte, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, oracleFileMax+1))
	if len(data) > oracleFileMax {
		return nil, fmt.Errorf("config reference %s exceeds its size limit", name)
	}
	return data, err
}

func verifyOracleCases(files map[string][]byte, cases []oracleCase) error {
	specs := oracleSpecs()
	if len(cases) != len(specs) {
		return errors.New("config reference case count differs")
	}
	for index, item := range cases {
		want := specs[index]
		if item.ID != want.id {
			return fmt.Errorf("config reference case differs at %d: %s", index, item.ID)
		}
		if err := verifyOracleEncoding(want, item, files); err != nil {
			return err
		}
	}
	return nil
}

func verifyOracleEncoding(want oracleSpec, item oracleCase, files map[string][]byte) error {
	if want.encoding == "" {
		if item.File != nil || item.Encoding != nil || len(item.Tables) != 0 || len(item.Rows) != 0 {
			return fmt.Errorf("unexpected database in %s", item.ID)
		}
		return nil
	}
	name := want.id + ".db"
	if item.File == nil || *item.File != name || item.Encoding == nil || *item.Encoding != want.encoding {
		return fmt.Errorf("config reference file or encoding metadata differs for %s", item.ID)
	}
	image := files[name]
	encoding := map[string]uint32{"UTF-8": encodingUTF8, "UTF-16le": encodingUTF16LE, "UTF-16be": encodingUTF16BE}
	if len(image) < encodingEnd || !strings.HasPrefix(string(image[:encodingOffset]), sqliteHeader) ||
		binary.BigEndian.Uint32(image[encodingOffset:encodingEnd]) != encoding[want.encoding] {
		return fmt.Errorf("config reference SQLite header differs for %s", item.ID)
	}
	return nil
}
