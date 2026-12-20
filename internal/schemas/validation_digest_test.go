package schemas

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	validationDigestA = leaf.Digest("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	validationDigestB = leaf.Digest("fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
)

func TestValidationBindingDigestIsVersioned(t *testing.T) {
	t.Parallel()
	t.Run("sorted entries and absent verification", testValidationBindingAbsent)
	t.Run("deno task defaults", testValidationBindingDenoTask)
	t.Run("deno lint defaults", testValidationBindingDenoLint)
	t.Run("empty arrays", testValidationBindingEmptyArrays)
	t.Run("malformed entries", testValidationBindingMalformedEntries)
}

func testValidationBindingAbsent(t *testing.T) {
	t.Helper()
	t.Parallel()
	portals := []PortalPermissions{{Alias: "docs"}, {Alias: "other"}}
	entries := []ValidationBindingEntry{
		{Kind: "zeta", Digest: validationDigestB, Hidden: true},
		{Kind: "alpha", Digest: validationDigestB, Hidden: true},
		{Kind: "alpha", Digest: validationDigestA, Hidden: true},
		{Kind: "alpha", Digest: validationDigestA, Hidden: false},
	}
	preimage := "exaix.validation.v1\x00" +
		`{"portal_alias":"docs","validation":[` +
		`{"digest":"` + string(validationDigestA) + `","hidden":false,"kind":"alpha"},` +
		`{"digest":"` + string(validationDigestA) + `","hidden":true,"kind":"alpha"},` +
		`{"digest":"` + string(validationDigestB) + `","hidden":true,"kind":"alpha"},` +
		`{"digest":"` + string(validationDigestB) + `","hidden":true,"kind":"zeta"}],` +
		`"verification":null,"version":1}`
	got, err := ValidationBindingDigest(portals, "docs", entries)
	if err != nil {
		t.Fatalf("validation digest: %v", err)
	}
	const wantHex = "4c96ce4d13ca0a9ae40b1a6480c92a7d3f7f36075d1cd55ea537d0ce3f9aaf17"
	assertDigestMatchesPreimage(t, "absent", preimage, wantHex)
	if string(got) != wantHex {
		t.Fatalf("validation digest = %s, want %s", got, wantHex)
	}
	again, err := ValidationBindingDigest(portals, "docs", entries)
	if err != nil || again != got {
		t.Fatalf("digest is not deterministic: %s, %v", again, err)
	}
	other, err := ValidationBindingDigest(portals, "other", entries)
	if err != nil || other == got {
		t.Fatalf("alias did not bind the digest: %s, %v", other, err)
	}
	hiddenFree, err := ValidationBindingDigest(portals, "docs", []ValidationBindingEntry{entries[3]})
	if err != nil || hiddenFree == got {
		t.Fatalf("hidden validation entry did not participate: %v", err)
	}
	empty, err := ValidationBindingDigest(portals, "docs", []ValidationBindingEntry{})
	if err != nil ||
		string(empty) != "392cbfbb4cea26c4b05385546d04eecc228d3d26f7a648d49e7db1bae73ddb37" {
		t.Fatalf("empty validation digest = %s, %v", empty, err)
	}
	if empty == got {
		t.Fatal("empty validation digest matched a non-empty validation list")
	}
}

func testValidationBindingDenoTask(t *testing.T) {
	t.Helper()
	t.Parallel()
	taskPortal, err := decodeAs[PortalPermissions](
		t, "portal_permissions.PortalPermissionsSchema",
		`{"alias":"task","target_path":"/p","verification":{"checks":[{"kind":"deno_task","task":"test"}]}}`,
	)
	if err != nil {
		t.Fatalf("decode deno_task portal: %v", err)
	}
	preimage := "exaix.validation.v1\x00" +
		`{"portal_alias":"task","validation":[],"verification":{"check_timeout_ms":300000,` +
		`"checks":[{"args":[],"kind":"deno_task","path":".","task":"test"}],` +
		`"max_repair_attempts":2,"output_max_chars":4000},"version":1}`
	const want = "a531ef0c00248ed9d440f977558b8396fa91e56084c58f3349ba1e70eeda5063"
	assertDigestMatchesPreimage(t, "deno_task", preimage, want)
	got, digestErr := ValidationBindingDigest([]PortalPermissions{taskPortal}, "task", nil)
	if digestErr != nil || string(got) != want {
		t.Fatalf("deno_task digest = %s, %v, want %s", got, digestErr, want)
	}
}

func testValidationBindingDenoLint(t *testing.T) {
	t.Helper()
	t.Parallel()
	lintPortal, err := decodeAs[PortalPermissions](
		t, "portal_permissions.PortalPermissionsSchema",
		`{"alias":"lint","target_path":"/p","verification":{"checks":[{"kind":"deno_lint"}]}}`,
	)
	if err != nil {
		t.Fatalf("decode deno_lint portal: %v", err)
	}
	preimage := "exaix.validation.v1\x00" +
		`{"portal_alias":"lint","validation":[],"verification":{"check_timeout_ms":300000,` +
		`"checks":[{"exclude":["node_modules/**","vendor/**"],` +
		`"include":["**/*.ts","**/*.tsx","**/*.mts","**/*.cts"],"kind":"deno_lint","policy":"unslop"}],` +
		`"max_repair_attempts":2,"output_max_chars":4000},"version":1}`
	const want = "b847f5b911a6e5409080b61502d47e1fef005a7f1da8e4617c0fe23bff4a85b6"
	assertDigestMatchesPreimage(t, "deno_lint", preimage, want)
	got, digestErr := ValidationBindingDigest([]PortalPermissions{lintPortal}, "lint", nil)
	if digestErr != nil || string(got) != want {
		t.Fatalf("deno_lint digest = %s, %v, want %s", got, digestErr, want)
	}
}

func testValidationBindingEmptyArrays(t *testing.T) {
	t.Helper()
	t.Parallel()
	manual := []PortalPermissions{{
		Alias: "manual",
		Verification: Set(PortalVerification{
			Checks: []VerificationCheck{
				{Kind: "deno_task", DenoTask: Set(DenoTaskCheck{Task: "fmt", Path: ".", Args: nil})},
				{Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
					Policy: "unslop", Include: []string{}, Exclude: nil,
				})},
			},
			MaxRepairAttempts: 2, CheckTimeoutMs: 300000, OutputMaxChars: 4000,
		}),
	}}
	preimage := "exaix.validation.v1\x00" +
		`{"portal_alias":"manual","validation":[],"verification":{"check_timeout_ms":300000,` +
		`"checks":[{"args":[],"kind":"deno_task","path":".","task":"fmt"},` +
		`{"exclude":[],"include":[],"kind":"deno_lint","policy":"unslop"}],` +
		`"max_repair_attempts":2,"output_max_chars":4000},"version":1}`
	const want = "f310bbde761dc1e6b5545aa9b742746b5111e7ac6c51e6d8333de513412b6485"
	assertDigestMatchesPreimage(t, "manual", preimage, want)
	got, err := ValidationBindingDigest(manual, "manual", nil)
	if err != nil || string(got) != want {
		t.Fatalf("manual digest = %s, %v, want %s", got, err, want)
	}
}

func testValidationBindingMalformedEntries(t *testing.T) {
	t.Helper()
	t.Parallel()
	portals := []PortalPermissions{{Alias: "docs"}}
	for _, tc := range []struct {
		name  string
		entry ValidationBindingEntry
	}{
		{"empty kind", ValidationBindingEntry{Kind: "", Digest: validationDigestA}},
		{"malformed digest", ValidationBindingEntry{Kind: "alpha", Digest: "bad"}},
		{"empty digest", ValidationBindingEntry{Kind: "alpha", Digest: ""}},
	} {
		got, err := ValidationBindingDigest(portals, "docs", []ValidationBindingEntry{tc.entry})
		if err == nil || got != "" {
			t.Errorf("%s: digest = %s, err = %v", tc.name, got, err)
		}
	}
}

func assertDigestMatchesPreimage(t *testing.T, name, preimage, want string) {
	t.Helper()
	sum := sha256.Sum256([]byte(preimage))
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("%s vector preimage digest = %s, want %s", name, got, want)
	}
}

func TestValidationBindingDigestRejectsMissingOrDuplicatePortal(t *testing.T) {
	t.Parallel()
	portals := []PortalPermissions{{Alias: "docs"}}
	checked := []struct {
		name       string
		portals    []PortalPermissions
		alias      string
		validation []ValidationBindingEntry
	}{
		{"no portals", nil, "docs", nil},
		{"missing alias", portals, "missing", nil},
		{"empty alias", portals, "", nil},
		{"empty portal and alias", []PortalPermissions{{Alias: ""}}, "", nil},
		{"duplicate alias", []PortalPermissions{{Alias: "docs"}, {Alias: "docs"}}, "docs", nil},
		{"unknown check", []PortalPermissions{{
			Alias:        "docs",
			Verification: Set(PortalVerification{Checks: []VerificationCheck{{Kind: "shell"}}}),
		}}, "docs", nil},
		{"empty checks", []PortalPermissions{{
			Alias:        "docs",
			Verification: Set(PortalVerification{Checks: []VerificationCheck{}}),
		}}, "docs", nil},
		{"task check without task", []PortalPermissions{{
			Alias:        "docs",
			Verification: Set(PortalVerification{Checks: []VerificationCheck{{Kind: "deno_task"}}}),
		}}, "docs", nil},
		{"lint check without lint", []PortalPermissions{{
			Alias:        "docs",
			Verification: Set(PortalVerification{Checks: []VerificationCheck{{Kind: "deno_lint"}}}),
		}}, "docs", nil},
		{"invalid task", []PortalPermissions{{
			Alias: "docs", Verification: Set(PortalVerification{Checks: []VerificationCheck{{
				Kind: "deno_task", DenoTask: Set(DenoTaskCheck{Task: "deploy", Path: "."}),
			}}}),
		}}, "docs", nil},
		{"forbidden task arg", []PortalPermissions{{
			Alias: "docs", Verification: Set(PortalVerification{Checks: []VerificationCheck{{
				Kind: "deno_task", DenoTask: Set(DenoTaskCheck{Task: "test", Path: ".", Args: []string{"-A"}}),
			}}}),
		}}, "docs", nil},
		{"unconfined task path", []PortalPermissions{{
			Alias: "docs", Verification: Set(PortalVerification{Checks: []VerificationCheck{{
				Kind: "deno_task", DenoTask: Set(DenoTaskCheck{Task: "test", Path: "../x"}),
			}}}),
		}}, "docs", nil},
		{"invalid lint policy", []PortalPermissions{{
			Alias: "docs", Verification: Set(PortalVerification{Checks: []VerificationCheck{{
				Kind: "deno_lint", DenoLint: Set(DenoLintCheck{Policy: "Bad Policy"}),
			}}}),
		}}, "docs", nil},
		{"unconfined lint glob", []PortalPermissions{{
			Alias: "docs", Verification: Set(PortalVerification{Checks: []VerificationCheck{{
				Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
					Policy: "unslop", Include: []string{"../x"},
				}),
			}}}),
		}}, "docs", nil},
		{"malformed validation digest", portals, "docs", []ValidationBindingEntry{{Kind: "alpha", Digest: "bad"}}},
	}
	for _, tc := range checked {
		got, err := ValidationBindingDigest(tc.portals, tc.alias, tc.validation)
		if err == nil || got != "" {
			t.Errorf("%s: digest = %q, err = %v", tc.name, got, err)
		}
	}
}
