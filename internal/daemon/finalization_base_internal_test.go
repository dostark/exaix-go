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

	got, err := finalizationBaseOID(format, placeholder, placeholder,
		l1.StepProgress{RunBase: string(base), ExportedBase: string(other)})
	if err != nil || got != base {
		t.Fatalf("placeholder base = %q, %v, want durable run base %q", got, err, base)
	}
	if _, err = finalizationBaseOID(format, placeholder, placeholder,
		l1.StepProgress{ExportedBase: string(base)}); err == nil {
		t.Fatal("placeholder base without durable run base succeeded")
	}
	if got, err = finalizationBaseOID(format, string(base), string(base), l1.StepProgress{}); err != nil ||
		got != base {
		t.Fatalf("concrete base = %q, %v, want %q", got, err, base)
	}
	if _, err = finalizationBaseOID(format, string(base), string(other), l1.StepProgress{}); err == nil {
		t.Fatal("mismatched concrete base and grant succeeded")
	}
}

func TestFixTrustedRunBaseOIDUsesDurableRunBaseAndConcreteBase(t *testing.T) {
	t.Parallel()
	const base = l0.GitOID("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	latest := l0.GitOID(strings.Repeat("b", len(base)))
	resolved := l0.GitOID(strings.Repeat("c", len(base)))
	placeholder := strings.Repeat("0", zeroRevisionLength)
	format := l0.GitObjectFormatSHA1

	got, err := trustedRunBaseOID(format, placeholder, l1.StepProgress{
		RunBase: string(base), ExportedBase: string(latest),
	}, resolved)
	if err != nil || got != base {
		t.Fatalf("placeholder run base = %q, %v, want %q", got, err, base)
	}
	got, err = trustedRunBaseOID(format, placeholder, l1.StepProgress{}, resolved)
	if err != nil || got != resolved {
		t.Fatalf("first attempt placeholder base = %q, %v, want resolved %q", got, err, resolved)
	}
	if _, err = trustedRunBaseOID(format, placeholder, l1.StepProgress{
		RunBase: string(l0.ZeroGitOID(format)),
	}, resolved); err == nil {
		t.Fatal("zero durable run base succeeded")
	}
	got, err = trustedRunBaseOID(format, string(base), l1.StepProgress{
		RunBase: string(base), ExportedBase: string(latest),
	}, resolved)
	if err != nil || got != base {
		t.Fatalf("concrete later step base = %q, %v, want %q", got, err, base)
	}
	if _, err = trustedRunBaseOID(format, "not-a-commit", l1.StepProgress{}, resolved); err == nil {
		t.Fatal("malformed concrete base succeeded")
	}
}
