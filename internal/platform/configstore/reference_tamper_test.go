package configstore

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const oracleFileMode = 0o600

func TestConfigReferenceRejectsTampering(t *testing.T) {
	t.Parallel()
	for _, item := range []struct {
		name, diagnostic string
		mutate           func(*testing.T, string)
	}{
		{"missing", "file set differs", removeFixture},
		{"extra", "file set differs", addFixture},
		{"symlink", "file set differs", linkFixture},
		{"modified payload", "payload digest differs", replaceFixture},
		{"rehashed payload", "generation differs", rehashFixture},
		{"wrong reference", "provenance differs", changeRevision},
		{"escaping manifest path", "payload digest differs", escapeManifest},
		{"absolute manifest path", "payload digest differs", absoluteManifestPath},
		{"oversized fixture", "exceeds its size limit", oversizedFixture},
		{"duplicate manifest key", "duplicate", duplicateManifestKey},
	} {
		t.Run(item.name, func(t *testing.T) {
			t.Parallel()
			dir := copyOracle(t)
			item.mutate(t, dir)
			if _, err := verifyConfigReference(dir); err == nil || !strings.Contains(err.Error(), item.diagnostic) {
				t.Fatalf("verify returned %v, want %q", err, item.diagnostic)
			}
		})
	}
}

func TestConfigReferenceRejectsDuplicateCaseAndWrongEncoding(t *testing.T) {
	t.Parallel()
	files, err := readOracleFiles(oracleDir())
	if err != nil {
		t.Fatal(err)
	}
	var cases []oracleCase
	if err = json.Unmarshal(files[oracleCaseFile], &cases); err != nil {
		t.Fatal(err)
	}
	duplicate := cases[0]
	cases[0] = cases[1]
	if err = verifyOracleCases(files, cases); err == nil || !strings.Contains(err.Error(), "case differs") {
		t.Fatalf("duplicate case returned %v", err)
	}
	cases[0] = duplicate
	files[duplicate.ID+".db"][encodingEnd-1] = encodingUTF16LE
	if err = verifyOracleCases(files, cases); err == nil || !strings.Contains(err.Error(), "SQLite header differs") {
		t.Fatalf("wrong encoding returned %v", err)
	}
}

func copyOracle(t *testing.T) string {
	t.Helper()
	files, err := readOracleFiles(oracleDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range files {
		writeOracleFile(t, filepath.Join(dir, name), data)
	}
	return dir
}

func writeOracleFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, oracleFileMode); err != nil {
		t.Fatal(err)
	}
}

func removeFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, oracleCaseFile)); err != nil {
		t.Fatal(err)
	}
}

func addFixture(t *testing.T, dir string) {
	t.Helper()
	writeOracleFile(t, filepath.Join(dir, "extra"), []byte("unexpected"))
}

func linkFixture(t *testing.T, dir string) {
	t.Helper()
	removeFixture(t, dir)
	link := filepath.Join(dir, oracleCaseFile)
	target := filepath.Join(t.TempDir(), oracleCaseFile)
	writeOracleFile(t, target, []byte("external"))
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func replaceFixture(t *testing.T, dir string) {
	t.Helper()
	writeOracleFile(t, filepath.Join(dir, oracleCaseFile), []byte("replaced"))
}

func rehashFixture(t *testing.T, dir string) {
	t.Helper()
	replaceFixture(t, dir)
	files, err := readOracleFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	rewriteOracleManifest(t, dir, func(manifest *oracleManifestData) {
		var generation strings.Builder
		for _, name := range oracleFiles() {
			if name != oracleManifest {
				manifest.Files[name] = oracleDigest(files[name])
				fmt.Fprintf(&generation, "%s\t%s\n", name, manifest.Files[name])
			}
		}
		manifest.Generation = oracleDigest([]byte(generation.String()))
	})
}

func changeRevision(t *testing.T, dir string) {
	t.Helper()
	rewriteOracleManifest(t, dir, func(manifest *oracleManifestData) { manifest.Revision = "different" })
}

func escapeManifest(t *testing.T, dir string) {
	t.Helper()
	rewriteOracleManifest(t, dir, func(manifest *oracleManifestData) {
		digest := manifest.Files[oracleCaseFile]
		delete(manifest.Files, oracleCaseFile)
		manifest.Files["../"+oracleCaseFile] = digest
	})
}

func absoluteManifestPath(t *testing.T, dir string) {
	t.Helper()
	rewriteOracleManifest(t, dir, func(manifest *oracleManifestData) {
		digest := manifest.Files[oracleCaseFile]
		delete(manifest.Files, oracleCaseFile)
		manifest.Files[filepath.Join(dir, oracleCaseFile)] = digest
	})
}

func oversizedFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.Truncate(filepath.Join(dir, oracleCaseFile), oracleFileMax+1); err != nil {
		t.Fatal(err)
	}
}

func duplicateManifestKey(t *testing.T, dir string) {
	t.Helper()
	writeOracleFile(t, filepath.Join(dir, oracleManifest), []byte(`{"suite":"one","suite":"two"}`))
}

func rewriteOracleManifest(t *testing.T, dir string, update func(*oracleManifestData)) {
	t.Helper()
	files, err := readOracleFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var manifest oracleManifestData
	if err = json.Unmarshal(files[oracleManifest], &manifest); err != nil {
		t.Fatal(err)
	}
	update(&manifest)
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeOracleFile(t, filepath.Join(dir, oracleManifest), data)
}
