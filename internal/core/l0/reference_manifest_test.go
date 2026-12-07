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
