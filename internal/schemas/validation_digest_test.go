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
	t.Run("safe integer bounds", testValidationBindingSafeIntegerBounds)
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
					Policy: "unslop", Include: []string{"**/*.ts"}, Exclude: nil,
				})},
			},
			MaxRepairAttempts: 2, CheckTimeoutMs: 300000, OutputMaxChars: 4000,
		}),
	}}
	preimage := "exaix.validation.v1\x00" +
		`{"portal_alias":"manual","validation":[],"verification":{"check_timeout_ms":300000,` +
		`"checks":[{"args":[],"kind":"deno_task","path":".","task":"fmt"},` +
		`{"exclude":[],"include":["**/*.ts"],"kind":"deno_lint","policy":"unslop"}],` +
		`"max_repair_attempts":2,"output_max_chars":4000},"version":1}`
	const want = "2c7bb7b16b9e76935a717dd272925e9d942d8890780a5f440339f37275873827"
	assertDigestMatchesPreimage(t, "manual", preimage, want)
	got, err := ValidationBindingDigest(manual, "manual", nil)
	if err != nil || string(got) != want {
		t.Fatalf("manual digest = %s, %v, want %s", got, err, want)
	}
}

func TestValidationBindingDigestRejectsMalformedAlias(t *testing.T) {
	t.Parallel()
	aliases := []struct {
		name  string
		alias string
	}{
		{"invalid utf8", "docs\xff"},
		{"leading space", " docs"},
		{"trailing space", "docs "},
		{"newline control", "docs\n"},
		{"nul control", "do\x00cs"},
		{"del control", "docs\x7f"},
	}
	for _, tc := range aliases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			portals := []PortalPermissions{{Alias: tc.alias}}
			got, err := ValidationBindingDigest(portals, tc.alias, nil)
			if err == nil || got != "" {
				t.Fatalf("alias %q: digest = %q, err = %v; want refusal", tc.alias, got, err)
			}
		})
	}
}

func TestValidationBindingDigestRejectsBothCheckKinds(t *testing.T) {
	t.Parallel()
	task := DenoTaskCheck{Task: "test", Path: ".", Args: []string{}}
	lint := DenoLintCheck{Policy: "unslop", Include: []string{"**/*.ts"}, Exclude: []string{}}
	for _, kind := range []string{"deno_task", "deno_lint"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			check := VerificationCheck{Kind: kind, DenoTask: Set(task), DenoLint: Set(lint)}
			got, err := ValidationBindingDigest(verificationCheckPortal(check), "docs", nil)
			if err == nil || got != "" {
				t.Fatalf("kind %s: digest = %q, err = %v; want refusal", kind, got, err)
			}
		})
	}
}

func TestValidationBindingDigestRejectsEmptyLintInclude(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		include []string
	}{
		{"nil include", nil},
		{"empty include", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check := VerificationCheck{Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
				Policy: "unslop", Include: tc.include,
			})}
			got, err := ValidationBindingDigest(verificationCheckPortal(check), "docs", nil)
			if err == nil || got != "" {
				t.Fatalf("include %v: digest = %q, err = %v; want refusal", tc.include, got, err)
			}
		})
	}
}

func testValidationBindingSafeIntegerBounds(t *testing.T) {
	t.Helper()
	t.Parallel()
	boundsPortal, err := decodeAs[PortalPermissions](
		t, "portal_permissions.PortalPermissionsSchema",
		`{"alias":"bounds","target_path":"/p","verification":{"checks":[{"kind":"deno_task","task":"test"}],`+
			`"max_repair_attempts":2,"check_timeout_ms":9007199254740991,"output_max_chars":9007199254740991}}`,
	)
	if err != nil {
		t.Fatalf("decode max safe integer portal: %v", err)
	}
	preimage := "exaix.validation.v1\x00" +
		`{"portal_alias":"bounds","validation":[],"verification":{"check_timeout_ms":9007199254740991,` +
		`"checks":[{"args":[],"kind":"deno_task","path":".","task":"test"}],` +
		`"max_repair_attempts":2,"output_max_chars":9007199254740991},"version":1}`
	const want = "eb1660ac3af6e319620d96df507182b8ecf9dc5868f5f96aff523d35d336123d"
	assertDigestMatchesPreimage(t, "max safe integer", preimage, want)
	got, err := ValidationBindingDigest([]PortalPermissions{boundsPortal}, "bounds", nil)
	if err != nil || string(got) != want {
		t.Fatalf("max safe integer digest = %s, %v, want %s", got, err, want)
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

func verificationCheckPortal(check VerificationCheck) []PortalPermissions {
	return []PortalPermissions{{
		Alias: "docs",
		Verification: Set(PortalVerification{
			Checks:            []VerificationCheck{check},
			MaxRepairAttempts: defaultVerificationRepairs,
			CheckTimeoutMs:    defaultVerificationTimeout,
			OutputMaxChars:    defaultVerificationOutChars,
		}),
	}}
}

func TestValidationBindingDigestRejectsMalformedVerification(t *testing.T) {
	t.Parallel()
	taskCheck := VerificationCheck{
		Kind:     "deno_task",
		DenoTask: Set(DenoTaskCheck{Task: "test", Path: ".", Args: []string{}}),
	}
	lintCheck := VerificationCheck{
		Kind: "deno_lint",
		DenoLint: Set(DenoLintCheck{
			Policy: "unslop", Include: []string{"**/*.ts"}, Exclude: []string{"vendor/**"},
		}),
	}
	withVerification := func(edit func(*PortalVerification)) []PortalPermissions {
		portals := verificationCheckPortal(taskCheck)
		verification := portals[0].Verification.Value
		edit(&verification)
		portals[0].Verification = Set(verification)
		return portals
	}
	taskEdit := func(edit func(*DenoTaskCheck)) []PortalPermissions {
		return withVerification(func(v *PortalVerification) {
			check := v.Checks[0].DenoTask.Value
			edit(&check)
			v.Checks[0].DenoTask = Set(check)
		})
	}
	lintEdit := func(edit func(*DenoLintCheck)) []PortalPermissions {
		return withVerification(func(v *PortalVerification) {
			v.Checks[0] = lintCheck
			check := v.Checks[0].DenoLint.Value
			edit(&check)
			v.Checks[0].DenoLint = Set(check)
		})
	}
	checked := []struct {
		name    string
		portals []PortalPermissions
	}{
		{"negative max repair attempts", withVerification(func(v *PortalVerification) { v.MaxRepairAttempts = -1 })},
		{"max repair attempts above limit", withVerification(func(v *PortalVerification) {
			v.MaxRepairAttempts = maxVerificationRepairs + 1
		})},
		{"zero check timeout", withVerification(func(v *PortalVerification) { v.CheckTimeoutMs = 0 })},
		{"check timeout above safe integer", withVerification(func(v *PortalVerification) {
			v.CheckTimeoutMs = maxSafeInteger + 1
		})},
		{"check timeout far above safe integer", withVerification(func(v *PortalVerification) {
			v.CheckTimeoutMs = 1 << 60
		})},
		{"zero output max chars", withVerification(func(v *PortalVerification) { v.OutputMaxChars = 0 })},
		{"output max chars above safe integer", withVerification(func(v *PortalVerification) {
			v.OutputMaxChars = maxSafeInteger + 1
		})},
		{"output max chars far above safe integer", withVerification(func(v *PortalVerification) {
			v.OutputMaxChars = 1 << 60
		})},
		{"invalid UTF-8 task path", taskEdit(func(c *DenoTaskCheck) { c.Path = "bad\xff" })},
		{"invalid UTF-8 task arg", taskEdit(func(c *DenoTaskCheck) { c.Args = []string{"ok", "arg\xff"} })},
		{"invalid UTF-8 lint include", lintEdit(func(c *DenoLintCheck) {
			c.Include = []string{"src/\xff.ts"}
		})},
		{"invalid UTF-8 lint exclude", lintEdit(func(c *DenoLintCheck) {
			c.Exclude = []string{"vendor/\xff/**"}
		})},
	}
	for _, tc := range checked {
		got, err := ValidationBindingDigest(tc.portals, "docs", nil)
		if err == nil || got != "" {
			t.Errorf("%s: digest = %q, err = %v", tc.name, got, err)
		}
	}
}

func TestValidationBindingDigestRejectsUTF8ReplacementAlias(t *testing.T) {
	t.Parallel()
	checked := []struct {
		name     string
		invalid  VerificationCheck
		replaced VerificationCheck
	}{
		{
			name: "task path",
			invalid: VerificationCheck{Kind: "deno_task", DenoTask: Set(DenoTaskCheck{
				Task: "test", Path: "bad\xff",
			})},
			replaced: VerificationCheck{Kind: "deno_task", DenoTask: Set(DenoTaskCheck{
				Task: "test", Path: "bad\ufffd",
			})},
		},
		{
			name: "task arg",
			invalid: VerificationCheck{Kind: "deno_task", DenoTask: Set(DenoTaskCheck{
				Task: "test", Path: ".", Args: []string{"arg\xff"},
			})},
			replaced: VerificationCheck{Kind: "deno_task", DenoTask: Set(DenoTaskCheck{
				Task: "test", Path: ".", Args: []string{"arg\ufffd"},
			})},
		},
		{
			name: "lint include",
			invalid: VerificationCheck{Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
				Policy: "unslop", Include: []string{"src/\xff.ts"},
			})},
			replaced: VerificationCheck{Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
				Policy: "unslop", Include: []string{"src/\ufffd.ts"},
			})},
		},
		{
			name: "lint exclude",
			invalid: VerificationCheck{Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
				Policy: "unslop", Include: []string{"**/*.ts"}, Exclude: []string{"vendor/\xff/**"},
			})},
			replaced: VerificationCheck{Kind: "deno_lint", DenoLint: Set(DenoLintCheck{
				Policy: "unslop", Include: []string{"**/*.ts"}, Exclude: []string{"vendor/\ufffd/**"},
			})},
		},
	}
	for _, tc := range checked {
		replacedDigest, err := ValidationBindingDigest(
			verificationCheckPortal(tc.replaced), "docs", nil,
		)
		if err != nil {
			t.Fatalf("%s: replacement digest error: %v", tc.name, err)
		}
		got, err := ValidationBindingDigest(
			verificationCheckPortal(tc.invalid), "docs", nil,
		)
		if err == nil || got != "" {
			t.Errorf("%s: digest = %q, err = %v, want rejection", tc.name, got, err)
		}
		if got == replacedDigest {
			t.Errorf("%s: invalid UTF-8 aliased U+FFFD digest %s", tc.name, got)
		}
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
