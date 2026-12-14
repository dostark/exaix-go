package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDispatchRejectsBadUsage(t *testing.T) {
	t.Parallel()
	cases := [][]string{
		nil,
		{"verify", baseDir},
		{commandCheck},
		{commandCheck, baseDir, baseDir},
		{commandCheck, "-resource-limit", "0", baseDir},
		{commandCheck, "-unknown", baseDir},
	}
	for _, args := range cases {
		if err := dispatch(context.Background(), args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("dispatch(%q) = %v, want the usage error", args, err)
		}
	}
}

func TestDispatchDigestPrintsTheLock(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := dispatch(context.Background(), []string{commandDigest, baseDir}, &out); err != nil {
		t.Fatal(err)
	}
	var lock map[string]string
	if err := json.Unmarshal(out.Bytes(), &lock); err != nil {
		t.Fatalf("digest output %q is not a JSON object: %v", out.String(), err)
	}
	if want := baseLock(t); len(lock) != len(want) || lock["runlifecycle.dfy"] != want["runlifecycle.dfy"] {
		t.Fatalf("digest = %v, want %v", lock, want)
	}
}

func TestDispatchStaticCheck(t *testing.T) {
	t.Parallel()
	lockPath := filepath.Join(t.TempDir(), lockFile)
	data, err := json.Marshal(baseLock(t))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(lockPath, data, filePerm); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = dispatch(context.Background(), []string{commandCheck, "-static", "-lock", lockPath, baseDir}, &out)
	if err != nil {
		t.Fatalf("the base component fails: %v\n%s", err, out.String())
	}
	dir, _ := buildCase(t, "weaker_ensures")
	out.Reset()
	err = dispatch(context.Background(), []string{commandCheck, "-static", "-lock", lockPath, dir}, &out)
	if !errors.Is(err, errProblems) || !strings.HasPrefix(out.String(), string(checkLock)+":") {
		t.Fatalf("weaker_ensures: %v\n%s", err, out.String())
	}
}

func TestCheckNeedsTheGoModuleNameForARefiningModule(t *testing.T) {
	t.Parallel()
	dir, _ := buildCase(t, "clean_refining")
	if _, err := check(context.Background(), options{dir: dir, dafny: defaultDafny, resourceLimit: 1}); err == nil {
		t.Fatal("check runs a refining module without -go-module-name")
	}
}

func TestReadJSONRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"unknown_field": `[{"file": "a.dfy", "declaration": "M.L", "kind": "k", "reason": "r", "line": 3}]`,
		"trailing_data": `[] []`,
	} {
		path := filepath.Join(t.TempDir(), name+".json")
		if err := os.WriteFile(path, []byte(text), filePerm); err != nil {
			t.Fatal(err)
		}
		if _, err := readApprovals(path); err == nil {
			t.Errorf("%s: readApprovals accepts %s", name, text)
		}
	}
}
