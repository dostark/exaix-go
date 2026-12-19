package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testEpoch           = int64(1704067200)
	testGateRecordEnv   = "FORMALGATE_TEST_GATE_RECORD"
	testRunnerRecordEnv = "FORMALGATE_TEST_RUNNER_RECORD"
	testGateExitEnv     = "FORMALGATE_TEST_GATE_EXIT"
	testRunnerExitEnv   = "FORMALGATE_TEST_RUNNER_EXIT"
	testProfilePath     = "tools/formalgate/profile.json"
	testLockPath        = "tools/formalgate/lock.json"
)

type fixtureEntry struct {
	name string
	data []byte
	dir  bool
}

type fixtureServer struct {
	mu       sync.Mutex
	files    map[string][]byte
	requests map[string]int
	total    int
}

func (s *fixtureServer) serve(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	s.mu.Lock()
	data, ok := s.files[name]
	if ok {
		s.requests[name]++
		s.total++
	}
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(data)
}

func (s *fixtureServer) setCLIFile(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files["provright-test-cli.tar.gz"] = data
}

func (s *fixtureServer) counts() (total int, requests map[string]int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	requests = map[string]int{}
	maps.Copy(requests, s.requests)
	return s.total, requests
}

type testFixture struct {
	root          string
	cacheDir      string
	serverURL     string
	server        *fixtureServer
	lock          toolLock
	profile       gateProfile
	gateScript    []byte
	runnerScript  []byte
	pluginDLL     []byte
	cliArchive    []byte
	pluginArchive []byte
	corpusArchive []byte
	stdout        bytes.Buffer
	stderr        bytes.Buffer
	wrapper       *wrapper
}

func bytesSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeTestFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func makeTarGz(t *testing.T, entries []fixtureEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for _, entry := range entries {
		mode := int64(archiveMode)
		typeflag := byte(tar.TypeReg)
		name := entry.name
		size := int64(len(entry.data))
		if entry.dir {
			mode = int64(dirMode)
			typeflag = tar.TypeDir
			size = 0
			name = strings.TrimSuffix(name, "/") + "/"
		}
		header := &tar.Header{
			Name: name, Mode: mode, Size: size, Typeflag: typeflag,
			ModTime: time.Unix(testEpoch, 0),
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if !entry.dir {
			if _, err := tw.Write(entry.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func defaultTestProfile() gateProfile {
	return gateProfile{
		SchemaVersion:          1,
		DafnyVersion:           "4.11.0",
		Profiles:               []string{"core-soundness", "lock-canonicalization", "subset-pure", "codegen-go"},
		ResourceLimit:          2000000,
		TargetBackend:          "go",
		ModelSuffix:            "Model",
		ContractsSuffix:        "Contracts",
		ImplSuffix:             "Impl",
		RequireContractedImpl:  true,
		RequireFunctionWitness: true,
	}
}

func testLockFor(serverURL, host string, fixture *testFixture) toolLock {
	cliName := "provright-test-cli.tar.gz"
	pluginName := "provright-test-plugin.tar.gz"
	corpusName := "provright-test-corpus.tar.gz"
	return toolLock{
		Version: "0.2.0", Tag: "v0.2.0", DafnyVersion: "4.11.0",
		SourceDateEpoch: testEpoch, BaseURL: serverURL,
		Assets: map[string]lockAsset{
			host: {
				Archive: cliName, SHA256: bytesSHA(fixture.cliArchive),
				Binaries: map[string]string{
					toolName:     bytesSHA(fixture.gateScript),
					corpusRunner: bytesSHA(fixture.runnerScript),
				},
			},
		},
		Plugin: lockPlugin{
			Archive: pluginName, SHA256: bytesSHA(fixture.pluginArchive),
			DLL: pluginFileName, DLLSHA256: bytesSHA(fixture.pluginDLL),
		},
		Corpus: lockCorpus{Archive: corpusName, SHA256: bytesSHA(fixture.corpusArchive)},
	}
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	fixture := &testFixture{}
	fixture.gateScript = []byte(`#!/bin/sh
if [ -n "$FORMALGATE_TEST_GATE_RECORD" ]; then
  printf 'ARG:%s\n' "$@" >> "$FORMALGATE_TEST_GATE_RECORD"
fi
# Report the pinned version lines.
if [ "$1" = "version" ]; then
  printf 'provright 0.2.0\ndafny 4.11.0\n'
  exit 0
fi
exit "${FORMALGATE_TEST_GATE_EXIT:-0}"
`)
	fixture.runnerScript = []byte(`#!/bin/sh
if [ -n "$FORMALGATE_TEST_RUNNER_RECORD" ]; then
  printf 'ARG:%s\n' "$@" >> "$FORMALGATE_TEST_RUNNER_RECORD"
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "--corpus" ]; then
      shift
      if [ "$#" -gt 0 ]; then
        printf 'CORPUS:%s\n' "$1" >> "$FORMALGATE_TEST_RUNNER_RECORD"
        if [ -f "$1/MIGRATION.md" ]; then
          printf 'CORPUS_OK\n' >> "$FORMALGATE_TEST_RUNNER_RECORD"
        fi
        # End corpus file check.
      fi
      # End corpus path check.
    fi
    shift
  done
fi
exit "${FORMALGATE_TEST_RUNNER_EXIT:-0}"
`)
	fixture.pluginDLL = []byte("stub FormalGateFacts.dll bytes\n")
	fixture.cliArchive = makeTarGz(t, []fixtureEntry{
		{name: toolName, data: fixture.gateScript},
		{name: corpusRunner, data: fixture.runnerScript},
	})
	fixture.pluginArchive = makeTarGz(t, []fixtureEntry{
		{name: pluginFileName, data: fixture.pluginDLL},
	})
	fixture.corpusArchive = makeTarGz(t, []fixtureEntry{
		{name: "base", dir: true},
		{name: "cases", dir: true},
		{name: "MIGRATION.md", data: []byte("# Migration\n")},
		{name: "base/runlifecycle/dafny/runlifecycle.dfy", data: []byte("module RunLifecycleModel {}\n")},
		{name: "cases/clean/case.json", data: []byte("{}\n")},
	})
	fixture.server = &fixtureServer{
		files: map[string][]byte{
			"provright-test-cli.tar.gz":    fixture.cliArchive,
			"provright-test-plugin.tar.gz": fixture.pluginArchive,
			"provright-test-corpus.tar.gz": fixture.corpusArchive,
		},
		requests: map[string]int{},
	}
	server := httptest.NewServer(http.HandlerFunc(fixture.server.serve))
	t.Cleanup(server.Close)
	fixture.serverURL = server.URL
	fixture.root = t.TempDir()
	fixture.cacheDir = t.TempDir()
	t.Setenv(cacheEnv, fixture.cacheDir)
	host := runtime.GOOS + "/" + runtime.GOARCH
	fixture.lock = testLockFor(server.URL, host, fixture)
	fixture.profile = defaultTestProfile()
	fixture.writeConfig(t)
	fixture.wrapper = newWrapper(fixture.root, &fixture.stdout, &fixture.stderr)
	fixture.wrapper.client = server.Client()
	fixture.wrapper.stdin = nil
	return fixture
}

func (fixture *testFixture) writeConfig(t *testing.T) {
	t.Helper()
	fixture.writeJSON(t, testLockPath, fixture.lock)
	fixture.writeJSON(t, testProfilePath, fixture.profile)
}

func (fixture *testFixture) writeJSON(t *testing.T, rel string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(fixture.root, filepath.FromSlash(rel)), append(data, '\n'), 0o644)
}

func (fixture *testFixture) run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	fixture.stdout.Reset()
	fixture.stderr.Reset()
	code = fixture.wrapper.run(context.Background(), args)
	return code, fixture.stdout.String(), fixture.stderr.String()
}

func (fixture *testFixture) cached(sha string) string {
	return filepath.Join(fixture.cacheDir, fixture.lock.Version, sha[:shaPrefixLength])
}

func (fixture *testFixture) cliSHA() string {
	return fixture.lock.Assets[runtime.GOOS+"/"+runtime.GOARCH].SHA256
}

func (fixture *testFixture) corpusSHA() string {
	return fixture.lock.Corpus.SHA256
}

func (fixture *testFixture) pluginSHA() string {
	return fixture.lock.Plugin.SHA256
}

func recordLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func readLinesPrefix(t *testing.T, path, prefix string) []string {
	t.Helper()
	var out []string
	for _, line := range recordLines(t, path) {
		if value, ok := strings.CutPrefix(line, prefix); ok {
			out = append(out, value)
		}
	}
	return out
}

func writeFakeDafny(t *testing.T, versionOutput string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dafny")
	script := "#!/bin/sh\nprintf '%s\\n' '" + versionOutput + "'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

//nolint:gocognit,gocyclo // The security and conformance test checks its fixtures together.
func TestLoadLockAndVerifyDigests(t *testing.T) {
	t.Run("valid_download", func(t *testing.T) {
		fixture := newTestFixture(t)
		code, stdout, stderr := fixture.run(t, "version")
		if code != 0 || stdout != "provright 0.2.0\ndafny 4.11.0\n" || stderr != "" {
			t.Fatalf("version = exit %d stdout=%q stderr=%q", code, stdout, stderr)
		}
		for _, sha := range []string{fixture.cliSHA(), fixture.pluginSHA(), fixture.corpusSHA()} {
			if _, err := os.Stat(fixture.cached(sha)); err != nil {
				t.Errorf("missing cache entry for %s: %v", sha[:8], err)
			}
		}
		if _, err := os.Stat(filepath.Join(fixture.cached(fixture.corpusSHA()), "corpus.tar.gz")); err != nil {
			t.Errorf("retained corpus archive missing: %v", err)
		}
	})
	t.Run("tampered_archive_download", func(t *testing.T) {
		fixture := newTestFixture(t)
		fixture.server.setCLIFile(append(append([]byte{}, fixture.cliArchive...), 'x'))
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "digest mismatch") {
			t.Fatalf("tampered download = exit %d stderr=%q", code, stderr)
		}
		if _, err := os.Lstat(fixture.cached(fixture.cliSHA())); !os.IsNotExist(err) {
			t.Fatalf("tampered download left a cache entry: %v", err)
		}
	})
	t.Run("tampered_cached_binary", func(t *testing.T) {
		fixture := newTestFixture(t)
		if code, _, stderr := fixture.run(t, "version"); code != 0 {
			t.Fatalf("initial version = exit %d stderr=%q", code, stderr)
		}
		binary := filepath.Join(fixture.cached(fixture.cliSHA()), binDirName, toolName)
		data, err := os.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		data[0] ^= 0xff
		if err := os.WriteFile(binary, data, binaryMode); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "digest mismatch") {
			t.Fatalf("tampered cached binary = exit %d stderr=%q", code, stderr)
		}
	})
	t.Run("tampered_plugin_dll", func(t *testing.T) {
		fixture := newTestFixture(t)
		if code, _, stderr := fixture.run(t, "version"); code != 0 {
			t.Fatalf("initial version = exit %d stderr=%q", code, stderr)
		}
		dll := filepath.Join(fixture.cached(fixture.pluginSHA()), pluginDirName, pluginFileName)
		data, err := os.ReadFile(dll)
		if err != nil {
			t.Fatal(err)
		}
		data[0] ^= 0xff
		if err := os.WriteFile(dll, data, archiveMode); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "digest mismatch") {
			t.Fatalf("tampered plugin DLL = exit %d stderr=%q", code, stderr)
		}
	})
	t.Run("tampered_retained_corpus", func(t *testing.T) {
		fixture := newTestFixture(t)
		if code, _, stderr := fixture.run(t, "version"); code != 0 {
			t.Fatalf("initial version = exit %d stderr=%q", code, stderr)
		}
		archive := filepath.Join(fixture.cached(fixture.corpusSHA()), corpusArchiveName)
		data, err := os.ReadFile(archive)
		if err != nil {
			t.Fatal(err)
		}
		data[0] ^= 0xff
		if err := os.WriteFile(archive, data, archiveMode); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "digest mismatch") {
			t.Fatalf("tampered retained corpus = exit %d stderr=%q", code, stderr)
		}
	})
	t.Run("missing_host_asset", func(t *testing.T) {
		fixture := newTestFixture(t)
		host := runtime.GOOS + "/" + runtime.GOARCH
		delete(fixture.lock.Assets, host)
		other := "linux/arm64"
		if host == other {
			other = "linux/amd64"
		}
		fixture.lock.Assets[other] = testLockFor(fixture.serverURL, other, fixture).Assets[other]
		fixture.writeConfig(t)
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "host asset") {
			t.Fatalf("missing host asset = exit %d stderr=%q", code, stderr)
		}
	})
}

func lockMap(t *testing.T, fixture *testFixture) map[string]any {
	t.Helper()
	data, err := json.Marshal(fixture.lock)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func profileMap(t *testing.T, profile gateProfile) map[string]any {
	t.Helper()
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func childMap(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key].(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object", key)
	}
	return value
}

func encodeAny(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

//nolint:gocognit // The security and conformance test checks its fixtures together.
func TestLoadLockAndProfileStrictDecode(t *testing.T) {
	fixture := newTestFixture(t)
	validLock := encodeAny(t, fixture.lock)
	validProfile := encodeAny(t, fixture.profile)
	t.Run("lock_rejections", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{name: "duplicate_key", data: bytes.Replace(validLock,
				[]byte(`"version": "0.2.0"`), []byte(`"version": "0.2.0", "version": "0.2.0"`), 1)},
			{name: "unknown_field", data: func() []byte {
				raw := lockMap(t, fixture)
				raw["extra"] = true
				return encodeAny(t, raw)
			}()},
			{name: "trailing", data: append(append([]byte{}, validLock...), []byte(" {}")...)},
			{name: "missing_field", data: func() []byte {
				raw := lockMap(t, fixture)
				delete(raw, "base_url")
				return encodeAny(t, raw)
			}()},
			{name: "invalid_host", data: func() []byte {
				raw := lockMap(t, fixture)
				assets := childMap(t, raw, "assets")
				for key, value := range assets {
					delete(assets, key)
					assets["linux/386"] = value
				}
				return encodeAny(t, raw)
			}()},
			{name: "invalid_base_url", data: func() []byte {
				raw := lockMap(t, fixture)
				raw["base_url"] = "ftp://example.com"
				return encodeAny(t, raw)
			}()},
			{name: "invalid_digest", data: func() []byte {
				raw := lockMap(t, fixture)
				raw["corpus"] = map[string]any{"archive": "corpus.tar.gz", "sha256": "bad"}
				return encodeAny(t, raw)
			}()},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := decodeLock(tc.data); err == nil {
					t.Fatalf("decodeLock accepts %s", tc.name)
				}
			})
		}
	})
	t.Run("profile_rejections", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{name: "duplicate_key", data: bytes.Replace(validProfile,
				[]byte(`"schema_version": 1`), []byte(`"schema_version": 1, "schema_version": 1`), 1)},
			{name: "unknown_field", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				raw["extra"] = true
				return encodeAny(t, raw)
			}()},
			{name: "trailing", data: append(append([]byte{}, validProfile...), []byte(" []")...)},
			{name: "missing_field", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				delete(raw, "dafny_version")
				return encodeAny(t, raw)
			}()},
			{name: "invalid_backend", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				raw["target_backend"] = "rust"
				return encodeAny(t, raw)
			}()},
			{name: "invalid_profile", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				raw["profiles"] = []string{"unknown"}
				return encodeAny(t, raw)
			}()},
			{name: "codegen_without_go", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				raw["target_backend"] = "none"
				return encodeAny(t, raw)
			}()},
			{name: "blank_suffix", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				raw["model_suffix"] = ""
				return encodeAny(t, raw)
			}()},
			{name: "duplicate_suffix", data: func() []byte {
				raw := profileMap(t, fixture.profile)
				raw["impl_suffix"] = "Model"
				return encodeAny(t, raw)
			}()},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := decodeProfile(tc.data); err == nil {
					t.Fatalf("decodeProfile accepts %s", tc.name)
				}
			})
		}
	})
	t.Run("profile_lock_version_mismatch", func(t *testing.T) {
		mismatch := newTestFixture(t)
		mismatch.profile.DafnyVersion = "4.10.0"
		mismatch.writeConfig(t)
		code, _, stderr := mismatch.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "differs from lock") {
			t.Fatalf("profile mismatch = exit %d stderr=%q", code, stderr)
		}
		total, _ := mismatch.server.counts()
		if total != 0 {
			t.Fatalf("profile mismatch downloaded %d assets", total)
		}
	})
}

func makeHostileArchive(t *testing.T, header *tar.Header, extra []fixtureEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if header.Size > 0 {
		if _, err := tw.Write(make([]byte, header.Size)); err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range extra {
		mode := int64(archiveMode)
		typeflag := byte(tar.TypeReg)
		if entry.dir {
			mode = int64(dirMode)
			typeflag = tar.TypeDir
		}
		h := &tar.Header{
			Name: entry.name, Mode: mode, Size: int64(len(entry.data)), Typeflag: typeflag,
			ModTime: time.Unix(testEpoch, 0),
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

//nolint:gocognit // The security and conformance test checks its fixtures together.
func TestExtractRejectsTraversalAndSymlinks(t *testing.T) {
	t.Run("hostile_entries", func(t *testing.T) {
		cases := []struct {
			name   string
			header *tar.Header
		}{
			{name: "traversal", header: &tar.Header{Name: "../evil", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}},
			{name: "absolute", header: &tar.Header{Name: "/etc/passwd", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}},
			{name: "symlink", header: &tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
			{name: "hardlink", header: &tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "file"}},
			{name: "fifo", header: &tar.Header{Name: "fifo", Typeflag: tar.TypeFifo}},
			{name: "device", header: &tar.Header{Name: "dev", Typeflag: tar.TypeChar}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				parent := t.TempDir()
				archive := filepath.Join(t.TempDir(), "hostile.tar.gz")
				if err := os.WriteFile(archive, makeHostileArchive(t, tc.header, nil), archiveMode); err != nil {
					t.Fatal(err)
				}
				dest := filepath.Join(parent, "extract")
				err := extractArchive(archive, dest)
				if err == nil {
					t.Fatalf("extractArchive accepts %s", tc.name)
				}
				if _, statErr := os.Lstat(filepath.Join(parent, "evil")); !os.IsNotExist(statErr) {
					t.Fatalf("traversal wrote outside dest: %v", statErr)
				}
			})
		}
	})
	t.Run("duplicate_file", func(t *testing.T) {
		header := &tar.Header{Name: "file", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}
		archive := filepath.Join(t.TempDir(), "duplicate.tar.gz")
		data := makeHostileArchive(t, header, []fixtureEntry{{name: "file", data: []byte("x")}})
		if err := os.WriteFile(archive, data, archiveMode); err != nil {
			t.Fatal(err)
		}
		if err := extractArchive(archive, filepath.Join(t.TempDir(), "extract")); err == nil {
			t.Fatal("extractArchive accepts a duplicate file path")
		}
	})
}

//nolint:gocognit,gocyclo // The security and conformance test checks its fixtures together.
func TestSymlinkedCacheRejected(t *testing.T) {
	t.Run("symlinked_base", func(t *testing.T) {
		fixture := newTestFixture(t)
		realBase := t.TempDir()
		linkBase := filepath.Join(t.TempDir(), "cache-link")
		if err := os.Symlink(realBase, linkBase); err != nil {
			t.Fatal(err)
		}
		t.Setenv(cacheEnv, linkBase)
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "symlink") {
			t.Fatalf("symlinked base = exit %d stderr=%q", code, stderr)
		}
		total, _ := fixture.server.counts()
		if total != 0 {
			t.Fatalf("symlinked base downloaded %d assets", total)
		}
	})
	t.Run("managed_child_symlink", func(t *testing.T) {
		fixture := newTestFixture(t)
		if code, _, stderr := fixture.run(t, "version"); code != 0 {
			t.Fatalf("initial version = exit %d stderr=%q", code, stderr)
		}
		binary := filepath.Join(fixture.cached(fixture.cliSHA()), binDirName, toolName)
		external := filepath.Join(t.TempDir(), "external-gate")
		data, err := os.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(external, data, binaryMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(binary); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(external, binary); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "symlink") {
			t.Fatalf("symlinked cached binary = exit %d stderr=%q", code, stderr)
		}
	})
	t.Run("symlinked_parent_override", func(t *testing.T) {
		fixture := newTestFixture(t)
		realParent := t.TempDir()
		linkParent := filepath.Join(t.TempDir(), "parent-link")
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatal(err)
		}
		t.Setenv(cacheEnv, filepath.Join(linkParent, "nested", "cache"))
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "symlink") {
			t.Fatalf("symlinked parent override = exit %d stderr=%q", code, stderr)
		}
	})
	t.Run("real_override_works", func(t *testing.T) {
		fixture := newTestFixture(t)
		override := filepath.Join(t.TempDir(), "nested", "cache")
		t.Setenv(cacheEnv, override)
		code, stdout, stderr := fixture.run(t, "version")
		if code != 0 || !strings.Contains(stdout, "provright 0.2.0") {
			t.Fatalf("real override = exit %d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if info, err := os.Stat(override); err != nil || !info.IsDir() {
			t.Fatalf("override cache directory missing: %v", err)
		}
	})
}

func TestVersionMismatchFailsClosed(t *testing.T) {
	t.Run("wrong_dafny_rejected_before_assets", func(t *testing.T) {
		fixture := newTestFixture(t)
		oldDafny := writeFakeDafny(t, "4.10.0+old")
		code, _, stderr := fixture.run(t, "check", "-dafny", oldDafny, ".")
		if code != 1 || !strings.Contains(stderr, "dafny version 4.10.0+old") {
			t.Fatalf("wrong Dafny = exit %d stderr=%q", code, stderr)
		}
		total, _ := fixture.server.counts()
		if total != 0 {
			t.Fatalf("wrong Dafny downloaded %d assets before rejection", total)
		}
	})
	t.Run("plus_suffix_accepted", func(t *testing.T) {
		fixture := newTestFixture(t)
		record := filepath.Join(t.TempDir(), "gate-record")
		t.Setenv(testGateRecordEnv, record)
		dafny := writeFakeDafny(t, "4.11.0+abc123")
		code, _, stderr := fixture.run(t, "check", "-dafny", dafny, ".")
		if code != 0 {
			t.Fatalf("accepted Dafny = exit %d stderr=%q", code, stderr)
		}
		args := readLinesPrefix(t, record, "ARG:")
		if len(args) == 0 || args[0] != "check" {
			t.Fatalf("verified gate was not invoked: %v", args)
		}
	})
	t.Run("profile_lock_dafny_mismatch", func(t *testing.T) {
		fixture := newTestFixture(t)
		fixture.profile.DafnyVersion = "4.10.0"
		fixture.writeConfig(t)
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "differs from lock") {
			t.Fatalf("profile mismatch = exit %d stderr=%q", code, stderr)
		}
		total, _ := fixture.server.counts()
		if total != 0 {
			t.Fatalf("profile mismatch downloaded %d assets", total)
		}
	})
}

func recordArgsAfter(t *testing.T, record string, start int) []string {
	t.Helper()
	args := readLinesPrefix(t, record, "ARG:")
	if start > len(args) {
		t.Fatalf("record has %d args, want at least %d", len(args), start)
	}
	return args[start:]
}

//nolint:gocognit,gocyclo // The security and conformance test checks its fixtures together.
func TestWrapperCommandsUseVerifiedAssets(t *testing.T) {
	fixture := newTestFixture(t)
	gateRecord := filepath.Join(t.TempDir(), "gate-record")
	runnerRecord := filepath.Join(t.TempDir(), "runner-record")
	t.Setenv(testGateRecordEnv, gateRecord)
	t.Setenv(testRunnerRecordEnv, runnerRecord)
	dafny := writeFakeDafny(t, "4.11.0")
	profilePath, err := filepath.Abs(filepath.Join(fixture.root, filepath.FromSlash(testProfilePath)))
	if err != nil {
		t.Fatal(err)
	}
	pluginPath := filepath.Join(fixture.cached(fixture.pluginSHA()), pluginDirName, pluginFileName)
	gateBin := filepath.Join(fixture.cached(fixture.cliSHA()), binDirName, toolName)
	runnerBin := filepath.Join(fixture.cached(fixture.cliSHA()), binDirName, corpusRunner)

	code, stdout, stderr := fixture.run(t, "version")
	if code != 0 || stdout != "provright 0.2.0\ndafny 4.11.0\n" {
		t.Fatalf("version = exit %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if args := recordArgsAfter(t, gateRecord, 0); !slices.Equal(args, []string{"version"}) {
		t.Fatalf("version gate argv = %v", args)
	}
	start := len(readLinesPrefix(t, gateRecord, "ARG:"))

	code, _, stderr = fixture.run(t, "check", "-dafny", dafny, "-lock", "lock.json",
		"-approved", "approved.json", "-go-module-name", "example.com/test", "-resource-limit", "12345", "folder")
	if code != 0 {
		t.Fatalf("check = exit %d stderr=%q", code, stderr)
	}
	wantCheck := []string{
		"check", "-profile", profilePath, "-plugin", pluginPath, "-dafny", dafny,
		"-lock", "lock.json", "-approved", "approved.json", "-go-module-name", "example.com/test",
		"-resource-limit", "12345", "folder",
	}
	if args := recordArgsAfter(t, gateRecord, start); !slices.Equal(args, wantCheck) {
		t.Fatalf("check gate argv = %v, want %v", args, wantCheck)
	}
	start = len(readLinesPrefix(t, gateRecord, "ARG:"))

	code, _, stderr = fixture.run(t, "digest", "-dafny", dafny, "folder")
	if code != 0 {
		t.Fatalf("digest = exit %d stderr=%q", code, stderr)
	}
	wantDigest := []string{"digest", "-profile", profilePath, "-plugin", pluginPath, "-dafny", dafny, "folder"}
	if args := recordArgsAfter(t, gateRecord, start); !slices.Equal(args, wantDigest) {
		t.Fatalf("digest gate argv = %v, want %v", args, wantDigest)
	}
	start = len(readLinesPrefix(t, gateRecord, "ARG:"))
	code, _, stderr = fixture.run(t, "check", "-plugin", "/tmp/evil.dll", ".")
	if code != 2 || stderr == "" {
		t.Fatalf("plugin override = exit %d stderr=%q", code, stderr)
	}
	if args := recordArgsAfter(t, gateRecord, start); len(args) != 0 {
		t.Fatalf("plugin override invoked gate: %v", args)
	}

	code, _, stderr = fixture.run(t, "corpus", "-dafny", dafny, "-parallel", "4", "-json")
	if code != 0 {
		t.Fatalf("corpus = exit %d stderr=%q", code, stderr)
	}
	runnerArgs := readLinesPrefix(t, runnerRecord, "ARG:")
	if len(runnerArgs) < 8 || runnerArgs[0] != "--corpus" || runnerArgs[2] != "--profiles" ||
		runnerArgs[3] != "core-soundness,lock-canonicalization,subset-pure,codegen-go" ||
		runnerArgs[4] != "--gate-cmd" || runnerArgs[5] != gateBin {
		t.Fatalf("corpus runner argv = %v", runnerArgs)
	}
	corpusDir := runnerArgs[1]
	if _, err := os.Stat(corpusDir); !os.IsNotExist(err) {
		t.Fatalf("corpus temp root was not removed: %v", err)
	}
	if !slices.Contains(recordLines(t, runnerRecord), "CORPUS_OK") {
		t.Fatal("runner did not see extracted corpus MIGRATION.md")
	}
	gateTokens := []string{
		"check", "-profile", profilePath, "-plugin", pluginPath, "-dafny", dafny,
		"-lock", "{lock}", "-approved", "{approved}", "-go-module-name", runnerModule, "{dafny_dir}",
	}
	gateValues := gateArgValues(runnerArgs)
	if !slices.Equal(gateValues, gateTokens) {
		t.Fatalf("corpus runner gate args = %v, want %v", gateValues, gateTokens)
	}
	tail := runnerArgs[len(runnerArgs)-3:]
	if !slices.Equal(tail, []string{"--parallel", "4", "--json"}) {
		t.Fatalf("corpus runner tail = %v", tail)
	}
	if _, err := os.Stat(runnerBin); err != nil {
		t.Fatalf("verified runner binary missing: %v", err)
	}
}

func gateArgValues(args []string) []string {
	var values []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--gate-arg" {
			values = append(values, args[i+1])
			i++
		}
	}
	return values
}

//nolint:gocognit,gocyclo // The security and conformance test checks its fixtures together.
func TestCacheReuseAfterVerifiedInstall(t *testing.T) {
	t.Run("reuse_without_download_and_fresh_corpus", func(t *testing.T) {
		fixture := newTestFixture(t)
		runnerRecord := filepath.Join(t.TempDir(), "runner-record")
		t.Setenv(testRunnerRecordEnv, runnerRecord)
		dafny := writeFakeDafny(t, "4.11.0")
		if code, _, stderr := fixture.run(t, "version"); code != 0 {
			t.Fatalf("first version = exit %d stderr=%q", code, stderr)
		}
		firstTotal, firstRequests := fixture.server.counts()
		if code, _, stderr := fixture.run(t, "version"); code != 0 {
			t.Fatalf("second version = exit %d stderr=%q", code, stderr)
		}
		secondTotal, secondRequests := fixture.server.counts()
		if firstTotal != 3 || secondTotal != firstTotal || len(secondRequests) != len(firstRequests) {
			t.Fatalf("cache reuse downloaded again: first=%d second=%d", firstTotal, secondTotal)
		}
		for i := range 2 {
			if code, _, stderr := fixture.run(t, "corpus", "-dafny", dafny); code != 0 {
				t.Fatalf("corpus %d = exit %d stderr=%q", i, code, stderr)
			}
		}
		if total, _ := fixture.server.counts(); total != firstTotal {
			t.Fatalf("corpus command downloaded extra assets: %d", total)
		}
		corpusPaths := readLinesPrefix(t, runnerRecord, "CORPUS:")
		if len(corpusPaths) != 2 || corpusPaths[0] == corpusPaths[1] {
			t.Fatalf("corpus temp paths = %v", corpusPaths)
		}
		for _, path := range corpusPaths {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("corpus temp path %s not removed: %v", path, err)
			}
		}
		if err := filepath.WalkDir(fixture.cacheDir, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.Name() == "cases" {
				t.Errorf("cache persisted an extracted corpus tree at %s", path)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("tampered_cache_corpus_binary_dll", func(t *testing.T) {
		for _, target := range []string{"binary", "dll", "corpus"} {
			t.Run(target, func(t *testing.T) {
				fixture := newTestFixture(t)
				if code, _, stderr := fixture.run(t, "version"); code != 0 {
					t.Fatalf("initial version = exit %d stderr=%q", code, stderr)
				}
				var path string
				switch target {
				case "binary":
					path = filepath.Join(fixture.cached(fixture.cliSHA()), binDirName, toolName)
				case "dll":
					path = filepath.Join(fixture.cached(fixture.pluginSHA()), pluginDirName, pluginFileName)
				case "corpus":
					path = filepath.Join(fixture.cached(fixture.corpusSHA()), corpusArchiveName)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data[0] ^= 0xff
				if err := os.WriteFile(path, data, archiveMode); err != nil {
					t.Fatal(err)
				}
				code, _, stderr := fixture.run(t, "version")
				if code != 1 || !strings.Contains(stderr, "digest mismatch") {
					t.Fatalf("tampered %s = exit %d stderr=%q", target, code, stderr)
				}
				if total, _ := fixture.server.counts(); total != 3 {
					t.Fatalf("tampered cache triggered download: total=%d", total)
				}
			})
		}
	})
}

func cacheEntries(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return names
	}
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return relErr
			}
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return names
}

//nolint:gocognit // The security and conformance test checks its fixtures together.
func TestInterruptedInstallCleansStagingAndFailsClosed(t *testing.T) {
	t.Run("rename_failure", func(t *testing.T) {
		fixture := newTestFixture(t)
		fixture.wrapper.rename = func(string, string) error {
			return errors.New("injected rename failure")
		}
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || !strings.Contains(stderr, "injected rename failure") {
			t.Fatalf("rename failure = exit %d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(fixture.cached(fixture.cliSHA())); !os.IsNotExist(err) {
			t.Fatalf("failed install left partial entry: %v", err)
		}
		for _, name := range cacheEntries(t, fixture.cacheDir) {
			if strings.Contains(name, stagingPrefix) {
				t.Fatalf("failed install left staging directory %s", name)
			}
		}
		fixture.wrapper.rename = os.Rename
		code, stdout, stderr := fixture.run(t, "version")
		if code != 0 || !strings.Contains(stdout, "provright 0.2.0") {
			t.Fatalf("clean retry = exit %d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
	t.Run("extraction_failure", func(t *testing.T) {
		fixture := newTestFixture(t)
		corrupt := []byte("not a gzip stream")
		fixture.server.setCLIFile(corrupt)
		host := runtime.GOOS + "/" + runtime.GOARCH
		asset := fixture.lock.Assets[host]
		asset.SHA256 = bytesSHA(corrupt)
		fixture.lock.Assets[host] = asset
		fixture.writeConfig(t)
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || stderr == "" {
			t.Fatalf("extraction failure = exit %d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(fixture.cached(fixture.cliSHA())); !os.IsNotExist(err) {
			t.Fatalf("failed extraction left partial entry: %v", err)
		}
		for _, name := range cacheEntries(t, fixture.cacheDir) {
			if strings.Contains(name, stagingPrefix) {
				t.Fatalf("failed extraction left staging directory %s", name)
			}
		}
		fixture.server.setCLIFile(fixture.cliArchive)
		fixture.lock = testLockFor(fixture.serverURL, host, fixture)
		fixture.writeConfig(t)
		code, stdout, stderr := fixture.run(t, "version")
		if code != 0 || !strings.Contains(stdout, "provright 0.2.0") {
			t.Fatalf("clean retry = exit %d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

// TestRepositoryHasNoInlineFormalGateAssets verifies that the cutover removed
// all inline plugin and fixture assets from the wrapper directory.
//
//nolint:gocognit // The cutover test checks directories, forbidden files, and expected wrapper files.
func TestRepositoryHasNoInlineFormalGateAssets(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, lockDir)
	required := []string{
		"archive.go", "cache.go", "commands.go", "lock.go", lockFileName,
		"main.go", "main_test.go", "profile.go", profileFileName,
	}
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != dir {
				t.Errorf("unexpected inline asset directory %s", path)
			}
			return nil
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".csproj") || name == "Facts.cs" ||
			name == "plugin" || name == "testdata" {
			t.Errorf("inline formal gate asset remains: %s", path)
		}
		if !slices.Contains(required, name) {
			t.Errorf("unexpected file in wrapper directory: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range required {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("missing wrapper file %s: %v", name, err)
		}
	}
}

// TestDependencyDocsMatchLock keeps the dependency registry and tooling guide in
// sync with the pinned lock and profile contracts.
//
//nolint:gocognit,gocyclo // The docs test checks both guides, lock fields, required commands and clean prose.
func TestDependencyDocsMatchLock(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	lockData, err := os.ReadFile(filepath.Join(root, lockDir, lockFileName))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := decodeLock(lockData)
	if err != nil {
		t.Fatal(err)
	}
	profileData, err := os.ReadFile(filepath.Join(root, lockDir, profileFileName))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := decodeProfile(profileData)
	if err != nil {
		t.Fatal(err)
	}
	if profile.DafnyVersion != lock.DafnyVersion {
		t.Fatalf("profile dafny_version %s differs from lock %s", profile.DafnyVersion, lock.DafnyVersion)
	}
	depsData, err := os.ReadFile(filepath.Join(root, "docs", "dependencies.md"))
	if err != nil {
		t.Fatal(err)
	}
	toolingData, err := os.ReadFile(filepath.Join(root, "docs", "tooling.md"))
	if err != nil {
		t.Fatal(err)
	}
	deps := string(depsData)
	tooling := string(toolingData)
	phaseNumber := regexp.MustCompile(`(?i)\bphase[\s_-]*\d+\b`)
	for _, doc := range []struct {
		name string
		text string
	}{{"dependencies.md", deps}, {"tooling.md", tooling}} {
		for _, want := range []string{
			lock.Version, lock.Tag, lock.BaseURL, "Apache-2.0", "FormalGateFacts.dll",
			"checksums.json", "source_date_epoch", "1704067200",
			"verified release receipt", "tag_commit", "assets", "plugin", "corpus",
		} {
			if !strings.Contains(doc.text, want) {
				t.Errorf("%s lacks %q", doc.name, want)
			}
		}
		for _, forbidden := range []string{"phase-", "D-280", "exaix-dev-docs"} {
			if strings.Contains(doc.text, forbidden) {
				t.Errorf("%s contains forbidden phase or parent reference %q", doc.name, forbidden)
			}
		}
		if phaseNumber.MatchString(doc.text) {
			t.Errorf("%s contains a phase-number token", doc.name)
		}
	}
	for _, want := range []string{
		"make verify", "make formalgate", "make formalgate-version",
		"EXAIX_GO_FORMALGATE_CACHE", lockFileName, profileFileName,
		"Updating the pin", "provright pin",
	} {
		if !strings.Contains(tooling, want) {
			t.Errorf("tooling.md lacks %q", want)
		}
	}
}

//nolint:gocognit // The test walks unsafe metadata values across two lock fields and checks escaped paths.
func TestCachePathRejectsUnsafeLockMetadata(t *testing.T) {
	values := []string{
		"", " ", "../escape", "0.2.0/../escape", `0.2.0\..\escape`,
		".hidden", ".", "..", "0.2.0/child", "0.1..0",
	}
	for _, field := range []string{"version", "tag"} {
		for i, value := range values {
			t.Run(field+"_"+strconv.Itoa(i), func(t *testing.T) {
				fixture := newTestFixture(t)
				if field == "version" {
					fixture.lock.Version = value
				} else {
					fixture.lock.Tag = value
				}
				fixture.writeConfig(t)
				code, _, stderr := fixture.run(t, "version")
				if code != 1 || stderr == "" {
					t.Fatalf("unsafe %s %q = exit %d stderr=%q", field, value, code, stderr)
				}
				entries, err := os.ReadDir(fixture.cacheDir)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatalf("unsafe %s left cache entries: %v", field, entries)
				}
				for _, escaped := range []string{
					filepath.Join(filepath.Dir(fixture.cacheDir), "escape"),
					filepath.Join(fixture.cacheDir, "escape"),
				} {
					if _, statErr := os.Lstat(escaped); !os.IsNotExist(statErr) {
						t.Fatalf("unsafe %s created escaped path %s: %v", field, escaped, statErr)
					}
				}
			})
		}
	}
}

//nolint:gocognit // The test covers declared, streamed and cache-staging oversized responses.
func TestDownloadRejectsOversizedResponse(t *testing.T) {
	t.Run("declared_length", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.FormatInt(maxArchiveBytes+1, 10))
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()
		dest := filepath.Join(t.TempDir(), "archive.tar.gz")
		wrapper := newWrapper(t.TempDir(), io.Discard, io.Discard)
		wrapper.client = server.Client()
		if err := wrapper.download(context.Background(), server.URL+"/archive", dest); err == nil {
			t.Fatal("download accepts a declared oversized response")
		}
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			t.Fatalf("oversized declared response left %s: %v", dest, err)
		}
	})
	t.Run("stream_without_length", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			chunk := make([]byte, 32*1024)
			remaining := maxArchiveBytes + 1
			for remaining > 0 {
				n := min(int64(len(chunk)), remaining)
				if _, err := w.Write(chunk[:n]); err != nil {
					return
				}
				remaining -= n
			}
		}))
		defer server.Close()
		dest := filepath.Join(t.TempDir(), "archive.tar.gz")
		wrapper := newWrapper(t.TempDir(), io.Discard, io.Discard)
		wrapper.client = server.Client()
		if err := wrapper.download(context.Background(), server.URL+"/archive", dest); err == nil {
			t.Fatal("download accepts an oversized streamed response")
		}
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			t.Fatalf("oversized streamed response left %s: %v", dest, err)
		}
	})
	t.Run("cache_entry_cleanup", func(t *testing.T) {
		fixture := newTestFixture(t)
		oversized := bytes.Repeat([]byte{0}, int(maxArchiveBytes+1))
		fixture.server.setCLIFile(oversized)
		code, _, stderr := fixture.run(t, "version")
		if code != 1 || stderr == "" {
			t.Fatalf("oversized cache download = exit %d stderr=%q", code, stderr)
		}
		if _, err := os.Lstat(fixture.cached(fixture.cliSHA())); !os.IsNotExist(err) {
			t.Fatalf("oversized download left cache entry: %v", err)
		}
		for _, name := range cacheEntries(t, fixture.cacheDir) {
			if strings.Contains(name, stagingPrefix) {
				t.Fatalf("oversized download left staging directory %s", name)
			}
		}
	})
}
