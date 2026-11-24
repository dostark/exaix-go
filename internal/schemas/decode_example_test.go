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

	flowBytes, err := os.ReadFile(filepath.Join("testdata", "authored", "flows", "feature-development.flow.yaml"))
	if err != nil {
		t.Fatalf("read real flow: %v", err)
	}
	flowDecoder, ok := schemas.Decoders()["flow.FlowSchema"]
	if !ok {
		t.Fatal("flow.FlowSchema is not registered in schemas.Decoders()")
	}
	decodedFlow, err := flowDecoder(flowBytes, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode real flow: %v", err)
	}
	flow, ok := decodedFlow.(schemas.Flow)
	if !ok || flow.ID != "feature-development" || flow.Name != "Feature Development Flow" ||
		len(flow.Steps) == 0 || flow.Steps[0].ID != "analyze-requirements" {
		t.Fatalf("decoded flow = %#v", decodedFlow)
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
