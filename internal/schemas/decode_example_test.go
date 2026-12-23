package schemas_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

func TestDecodeRealFileThroughTheExportedAPI(t *testing.T) {
	t.Parallel()

	configBytes, err := os.ReadFile(filepath.Join("testdata", "config", "exa.config.sample.toml"))
	if err != nil {
		t.Fatalf("read sample config: %v", err)
	}
	cfg, err := schemas.DecodeConfig(configBytes, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode sample config: %v", err)
	}
	if cfg.System.Root != "./" {
		t.Fatalf("decoded config root does not match the sample: %+v", cfg.System)
	}

	sidecarBytes, err := os.ReadFile(filepath.Join("testdata", "authored", "skills", "code-review", "exaix.yaml"))
	if err != nil {
		t.Fatalf("read real skill sidecar: %v", err)
	}
	sidecarDecoder, ok := schemas.Decoders()["skill_folder.SkillSidecarSchema"]
	if !ok {
		t.Fatal("skill_folder.SkillSidecarSchema is not registered in schemas.Decoders()")
	}
	decodedSidecar, err := sidecarDecoder(sidecarBytes, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode real skill sidecar: %v", err)
	}
	if _, ok := decodedSidecar.(schemas.SkillSidecar); !ok {
		t.Fatalf("decoded sidecar = %#v", decodedSidecar)
	}

	envBytes, err := os.ReadFile(filepath.Join("testdata", "envelope", "canonical.json"))
	if err != nil {
		t.Fatalf("read canonical envelope: %v", err)
	}
	digest, err := schemas.EnvelopeDigest(envBytes, schemas.AuthorityBindingsDigestSpec())
	if err != nil || digest != "a3aaeedf07138f74ccd4f6faef217eecebfd8f42b92a4fea019c917f97483634" {
		t.Fatalf("envelope digest = %q, err = %v", digest, err)
	}
}
