package credential_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

func TestSecretRedactionAndBounds(t *testing.T) {
	const rawSecret = "sk-test-secret-redaction-1234"
	sec, err := credential.NewSecret(rawSecret)
	if err != nil || sec.IsZero() {
		t.Fatalf("NewSecret error = %v", err)
	}
	encodedJSON, err := json.Marshal(sec)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("check", "secret", sec)
	formatted := fmt.Sprintf("%s|%v|%#v|%s|%s", sec, sec, sec, encodedJSON, logBuf.String())
	if strings.Contains(formatted, rawSecret) {
		t.Fatalf("secret leaked in formatted output: %s", formatted)
	}

	var seen string
	if err := sec.WithBytes(func(b []byte) error {
		seen = string(b)
		b[0] = 'X'
		return nil
	}); err != nil || seen != rawSecret {
		t.Fatalf("WithBytes seen = %q, err = %v", seen, err)
	}
	if err := sec.WithBytes(func(b []byte) error {
		if string(b) != rawSecret {
			t.Fatalf("internal secret mutated to %q", string(b))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, invalid := range []string{
		"",
		"has space",
		"has\ttab",
		"has\nnewline",
		"non-ascii-é",
		strings.Repeat("a", credential.MaxSecretBytes+1),
	} {
		if _, err := credential.NewSecret(invalid); !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("NewSecret(%q) error = %v, want ErrUnavailable", invalid, err)
		}
	}
}

func TestEnvSourceAndResolverSemantics(t *testing.T) {
	t.Setenv(credential.EnvCompatTestAPIKey, "")
	t.Setenv(credential.EnvDeepSeekAPIKey, "bad key with spaces")
	t.Setenv(credential.EnvOpenAIAPIKey, "sk-valid-openai")
	boot := platform.SnapshotBootEnvironment(
		credential.EnvCompatTestAPIKey, credential.EnvDeepSeekAPIKey, credential.EnvOpenAIAPIKey,
	)

	t.Setenv(credential.EnvCompatTestAPIKey, "sk-fallback")
	fallbackBoot := platform.SnapshotBootEnvironment(credential.EnvCompatTestAPIKey)
	resolver := credential.NewResolver(credential.NewEnvSource(boot), credential.NewEnvSource(fallbackBoot))

	res, err := resolver.Lookup(t.Context(), credential.EnvCompatTestAPIKey)
	if err != nil || res.Source != credential.SourceEnvironment {
		t.Fatalf("empty primary should fall through to second source: res=%+v err=%v", res, err)
	}

	badRes, err := resolver.Lookup(t.Context(), credential.EnvDeepSeekAPIKey)
	if !errors.Is(err, credential.ErrUnavailable) || badRes.Source != credential.SourceEnvironment {
		t.Fatalf("invalid nonempty credential must fail closed without fallthrough: res=%+v err=%v", badRes, err)
	}

	unknownRes, err := resolver.Lookup(t.Context(), "UNAPPROVED_VAR")
	if !errors.Is(err, credential.ErrUnavailable) || unknownRes.Source != credential.SourceNone {
		t.Fatalf("unapproved credential name = %+v, %v", unknownRes, err)
	}
}
