package l0

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

//go:embed testdata/reference
var referenceTree embed.FS

const (
	manifestPath    = "testdata/reference/manifest.json"
	referenceFolder = "testdata/reference"
	pinnedParent    = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
)

type referenceManifest struct {
	SchemaVersion   int               `json:"schema_version"`
	ReferenceParent string            `json:"reference_parent"`
	Files           map[string]string `json:"files"`
}

// verifyReferenceManifest checks the pinned parent, the exact file set and the digest of every fixture file.
func verifyReferenceManifest(fsys fs.FS) error {
	raw, err := fs.ReadFile(fsys, manifestPath)
	if err != nil {
		return err
	}
	var manifest referenceManifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decodeErr := decoder.Decode(&manifest); decodeErr != nil {
		return fmt.Errorf("manifest: %w", decodeErr)
	}
	if manifest.SchemaVersion != 1 || manifest.ReferenceParent != pinnedParent {
		return errors.New("manifest: wrong schema version or reference parent")
	}
	entries, err := fs.ReadDir(fsys, referenceFolder)
	if err != nil {
		return err
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() != "manifest.json" {
			names = append(names, entry.Name())
		}
	}
	listed := slices.Sorted(maps.Keys(manifest.Files))
	slices.Sort(names)
	if !slices.Equal(names, listed) {
		return fmt.Errorf("manifest lists %v but the directory holds %v", listed, names)
	}
	for _, name := range listed {
		data, err := fs.ReadFile(fsys, referenceFolder+"/"+name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != manifest.Files[name] {
			return fmt.Errorf("%s: digest mismatch", name)
		}
	}
	return nil
}

func cloneReferenceTree(t *testing.T) fstest.MapFS {
	t.Helper()
	tree := fstest.MapFS{}
	err := fs.WalkDir(referenceTree, referenceFolder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, readErr := referenceTree.ReadFile(path)
		tree[path] = &fstest.MapFile{Data: data}
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestReferenceManifestMatchesTheFixtureFiles(t *testing.T) {
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
}

func TestReferenceManifestVerificationRejectsTampering(t *testing.T) {
	tests := map[string]func(tree fstest.MapFS){
		"changed fixture byte": func(tree fstest.MapFS) {
			file := tree[compatibleFixturePath]
			file.Data = append(file.Data, ' ')
		},
		"changed provider selection byte": func(tree fstest.MapFS) {
			file := tree[selectionFixture]
			file.Data = append(file.Data, ' ')
		},
		"changed planning tools byte": func(tree fstest.MapFS) {
			file := tree[planningToolsFixturePath]
			file.Data = append(file.Data, ' ')
		},
		"extra fixture file": func(tree fstest.MapFS) {
			tree[referenceFolder+"/extra.json"] = &fstest.MapFile{Data: []byte("{}")}
		},
		"missing fixture file": func(tree fstest.MapFS) { delete(tree, referenceFolder+"/cost.json") },
		"wrong reference parent": func(tree fstest.MapFS) {
			tree[manifestPath].Data = bytes.Replace(tree[manifestPath].Data, []byte(pinnedParent), []byte("0000"), 1)
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			tree := cloneReferenceTree(t)
			mutate(tree)
			if err := verifyReferenceManifest(tree); err == nil {
				t.Fatal("a tampered reference tree passed verification")
			}
		})
	}
	t.Run("changed route with refreshed digest", func(t *testing.T) {
		checkCompatibleReferenceTamper(t)
	})
}

func checkCompatibleReferenceTamper(t *testing.T) {
	t.Helper()
	tree := cloneReferenceTree(t)
	fixture := loadCompatibleReference(t, tree)
	test := fixture.Routes[0]
	if test.Go == nil || test.Go.Reason != "" {
		t.Fatal("first compatible case must be a successful Go route")
	}
	test.Go.Model = "tampered-model"
	data, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	tree[compatibleFixturePath].Data = data
	var manifest referenceManifest
	if err = json.Unmarshal(tree[manifestPath].Data, &manifest); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	manifest.Files["compatible_chat.json"] = hex.EncodeToString(digest[:])
	tree[manifestPath].Data, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyReferenceManifest(tree); err != nil {
		t.Fatal(err)
	}
	if err = replayCompatibleRoute(loadCompatibleReference(t, tree).Routes[0]); err == nil {
		t.Fatal("route replay accepted a changed expected model with a valid digest")
	}
}

const (
	// The suite ID that the parent request-to-plan recorder writes into its files.
	requestToPlanSuite = "request-to-plan-v1"
	// The SHA-256 of the frozen deno.lock that the recorder verifies before it collects.
	pinnedLockfile = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
)

// requestToPlanFiles returns the fixture files that the parent request-to-plan recorder owns.
func requestToPlanFiles() []string {
	return []string{"request_file.json", "planning_prompt.json", "plan_parse.json", "plan_render.json"}
}

type fixtureProvenance struct {
	SchemaVersion int     `json:"schema_version"`
	Suite         string  `json:"suite"`
	Reference     string  `json:"reference"`
	Lockfile      *string `json:"lockfile"`
}

// verifyRequestToPlanProvenance checks the producer metadata of every request-to-plan file. The plan_parse.json
// file was recorded without a lockfile field and v1 files stay byte-identical (D-261-12), so the field is checked
// where present.
func verifyRequestToPlanProvenance(fsys fs.FS) error {
	for _, name := range requestToPlanFiles() {
		raw, err := fs.ReadFile(fsys, referenceFolder+"/"+name)
		if err != nil {
			return err
		}
		var header fixtureProvenance
		if err := json.Unmarshal(raw, &header); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		switch {
		case header.SchemaVersion != 1 || header.Suite != requestToPlanSuite:
			return fmt.Errorf("%s: suite %q version %d", name, header.Suite, header.SchemaVersion)
		case header.Reference != pinnedParent:
			return fmt.Errorf("%s: reference %q differs from the frozen producer", name, header.Reference)
		case header.Lockfile != nil && *header.Lockfile != pinnedLockfile:
			return fmt.Errorf("%s: lockfile %q differs from the frozen producer", name, *header.Lockfile)
		}
	}
	return nil
}

// TestRequestToPlanFixtureProvenance accepts the committed producer metadata and refuses a file from another
// suite, reference or lockfile.
func TestRequestToPlanFixtureProvenance(t *testing.T) {
	if err := verifyRequestToPlanProvenance(referenceTree); err != nil {
		t.Fatal(err)
	}
	tampered := map[string][2]string{
		"other suite":     {"request_file.json", `"suite": "request-to-plan-v2"`},
		"other reference": {"plan_parse.json", `"reference": "0000000000000000000000000000000000000000"`},
		"other lockfile":  {"plan_render.json", `"lockfile": "` + strings.Repeat("0", sha256.Size*2) + `"`},
	}
	original := map[string]string{
		"other suite":     `"suite": "request-to-plan-v1"`,
		"other reference": `"reference": "` + pinnedParent + `"`,
		"other lockfile":  `"lockfile": "` + pinnedLockfile + `"`,
	}
	for name, change := range tampered {
		fsys := tamperedRequestToPlanFS(t, change[0], original[name], change[1])
		if err := verifyRequestToPlanProvenance(fsys); err == nil {
			t.Errorf("%s: the provenance check accepted the file", name)
		}
	}
}

// tamperedRequestToPlanFS copies the request-to-plan files and replaces one header field in file.
func tamperedRequestToPlanFS(t *testing.T, file, from, to string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, name := range requestToPlanFiles() {
		raw, err := fs.ReadFile(referenceTree, referenceFolder+"/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if name == file {
			if !strings.Contains(string(raw), from) {
				t.Fatalf("%s has no %s", name, from)
			}
			raw = []byte(strings.Replace(string(raw), from, to, 1))
		}
		fsys[referenceFolder+"/"+name] = &fstest.MapFile{Data: raw}
	}
	return fsys
}
