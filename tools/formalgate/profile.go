package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const backendNone = "none"

type gateProfile struct {
	SchemaVersion          int      `json:"schema_version"`
	DafnyVersion           string   `json:"dafny_version"`
	Profiles               []string `json:"profiles"`
	WarnContradictory      bool     `json:"warn_contradictory"`
	ResourceLimit          int      `json:"resource_limit"`
	TargetBackend          string   `json:"target_backend"`
	GoModuleName           string   `json:"go_module_name,omitempty"`
	ModelSuffix            string   `json:"model_suffix"`
	ContractsSuffix        string   `json:"contracts_suffix"`
	ImplSuffix             string   `json:"impl_suffix"`
	RequireContractedImpl  bool     `json:"require_contracted_impl"`
	RequireFunctionWitness bool     `json:"require_function_witness"`
}

func decodeProfile(data []byte) (gateProfile, error) {
	var profile gateProfile
	fields := []string{
		"schema_version", "dafny_version", "profiles", "warn_contradictory",
		"resource_limit", "target_backend", "model_suffix", "contracts_suffix",
		"impl_suffix", "require_contracted_impl", "require_function_witness",
	}
	if err := requireJSONFields(data, fields); err != nil {
		return profile, fmt.Errorf("decode profile.json: %w", err)
	}
	if err := rejectNullOptionalField(data, "go_module_name"); err != nil {
		return profile, fmt.Errorf("decode profile.json: %w", err)
	}
	if err := decodeStrictJSON(data, &profile); err != nil {
		return profile, fmt.Errorf("decode profile.json: %w", err)
	}
	if err := validateProfile(profile); err != nil {
		return profile, fmt.Errorf("invalid profile.json: %w", err)
	}
	return profile, nil
}

func validateProfile(profile gateProfile) error {
	if profile.SchemaVersion != 1 {
		return fmt.Errorf("schema_version = %d, want 1", profile.SchemaVersion)
	}
	if strings.TrimSpace(profile.DafnyVersion) == "" {
		return errors.New("dafny_version must be non-blank")
	}
	if err := validateProfiles(profile.Profiles); err != nil {
		return err
	}
	if profile.ResourceLimit <= 0 {
		return fmt.Errorf("resource_limit = %d, want positive", profile.ResourceLimit)
	}
	if profile.TargetBackend != "go" && profile.TargetBackend != backendNone {
		return fmt.Errorf("target_backend %q is not go or none", profile.TargetBackend)
	}
	if profile.TargetBackend == backendNone && containsString(profile.Profiles, "codegen-go") {
		return errors.New("codegen-go requires target_backend go")
	}
	return validateSuffixes(profile)
}

func validateProfiles(profilesList []string) error {
	if len(profilesList) == 0 {
		return errors.New("profiles must be non-empty")
	}
	seen := map[string]struct{}{}
	for _, name := range profilesList {
		if !validProfileName(name) {
			return fmt.Errorf("unknown profile %q", name)
		}
		if _, exists := seen[name]; exists {
			return fmt.Errorf("duplicate profile %q", name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func validProfileName(name string) bool {
	switch name {
	case "core-soundness", "lock-canonicalization", "subset-pure", "codegen-go":
		return true
	default:
		return false
	}
}

func validateSuffixes(profile gateProfile) error {
	if strings.TrimSpace(profile.ModelSuffix) == "" || strings.TrimSpace(profile.ContractsSuffix) == "" ||
		strings.TrimSpace(profile.ImplSuffix) == "" {
		return errors.New("suffixes must be non-blank")
	}
	if profile.ModelSuffix == profile.ContractsSuffix || profile.ModelSuffix == profile.ImplSuffix ||
		profile.ContractsSuffix == profile.ImplSuffix {
		return errors.New("suffixes must be distinct")
	}
	return nil
}

func containsString(values []string, want string) bool {
	return slices.Contains(values, want)
}
