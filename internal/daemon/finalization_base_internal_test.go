package daemon

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestFinalizationBaseOIDUsesExportedBaseForPlaceholder(t *testing.T) {
	t.Parallel()
	const base = l0.GitOID("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	other := l0.GitOID(strings.Repeat("b", len(base)))
	placeholder := strings.Repeat("0", zeroRevisionLength)
	format := l0.GitObjectFormatSHA1

	got, err := finalizationBaseOID(
		format, placeholder, placeholder, l1.StepProgress{ExportedBase: string(base)},
	)
	if err != nil || got != base {
		t.Fatalf("placeholder base = %q, %v, want exported base %q", got, err, base)
	}
	if _, err = finalizationBaseOID(format, placeholder, placeholder, l1.StepProgress{}); err == nil {
		t.Fatal("placeholder base without exported base succeeded")
	}
	if got, err = finalizationBaseOID(format, string(base), string(base), l1.StepProgress{}); err != nil ||
		got != base {
		t.Fatalf("concrete base = %q, %v, want %q", got, err, base)
	}
	if _, err = finalizationBaseOID(format, string(base), string(other), l1.StepProgress{}); err == nil {
		t.Fatal("mismatched concrete base and grant succeeded")
	}
}
