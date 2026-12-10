package main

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
	referenceFolder = "testdata/reference"
	manifestName    = "manifest.json"
	pinnedParent    = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	pinnedLockfile  = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	referenceSuite  = "scenario-runner-v1"
)

type referenceManifest struct {
	SchemaVersion   int               `json:"schema_version"`
	ReferenceParent string            `json:"reference_parent"`
	Files           map[string]string `json:"files"`
}

// fixtureHead is the provenance every recorded fixture file carries.
type fixtureHead struct {
	SchemaVersion int    `json:"schema_version"`
	Suite         string `json:"suite"`
	Reference     string `json:"reference"`
	Lockfile      string `json:"lockfile"`
}

// verifyReferenceManifest checks the pinned parent, the exact file set and the digest of every fixture file.
func verifyReferenceManifest(fsys fs.FS) error {
	raw, err := fs.ReadFile(fsys, referenceFolder+"/"+manifestName)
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
		if entry.Name() != manifestName {
			names = append(names, entry.Name())
		}
	}
	listed := slices.Sorted(maps.Keys(manifest.Files))
	slices.Sort(names)
	if !slices.Equal(names, listed) {
		return fmt.Errorf("manifest lists %v but the directory holds %v", listed, names)
	}
	for _, name := range listed {
		data, readErr := fs.ReadFile(fsys, referenceFolder+"/"+name)
		if readErr != nil {
			return readErr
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
		data, readErr := fs.ReadFile(referenceTree, path)
		tree[path] = &fstest.MapFile{Data: data}
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// readReference decodes one verified fixture file and checks its provenance.
func readReference[T any](t *testing.T, name string) T {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatalf("reference manifest: %v", err)
	}
	raw, err := referenceTree.ReadFile(referenceFolder + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var head fixtureHead
	if err := json.Unmarshal(raw, &head); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if head.SchemaVersion != 1 || head.Suite != referenceSuite || head.Reference != pinnedParent ||
		head.Lockfile != pinnedLockfile {
		t.Fatalf("%s: provenance = %+v", name, head)
	}
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return value
}

func TestReferenceManifestVerifiesAndRejectsTamper(t *testing.T) {
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatalf("committed reference: %v", err)
	}
	const victim = referenceFolder + "/schema_cases.json"
	tampers := map[string]func(fstest.MapFS){
		"changed byte": func(tree fstest.MapFS) {
			data := bytes.Clone(tree[victim].Data)
			data[len(data)/2] ^= 1
			tree[victim] = &fstest.MapFile{Data: data}
		},
		"extra file": func(tree fstest.MapFS) {
			tree[referenceFolder+"/extra.json"] = &fstest.MapFile{Data: []byte("{}")}
		},
		"missing file": func(tree fstest.MapFS) { delete(tree, victim) },
		"other parent": func(tree fstest.MapFS) {
			path := referenceFolder + "/" + manifestName
			data := bytes.Replace(tree[path].Data, []byte(pinnedParent), []byte("0000000"), 1)
			tree[path] = &fstest.MapFile{Data: data}
		},
	}
	for name, tamper := range tampers {
		t.Run(name, func(t *testing.T) {
			tree := cloneReferenceTree(t)
			tamper(tree)
			if err := verifyReferenceManifest(tree); err == nil {
				t.Fatal("tampered reference verified")
			}
		})
	}
}
