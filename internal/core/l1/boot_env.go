package l1

import "strings"

// BootEnvironment is the Layer 1 view of the allowlisted startup environment.
type BootEnvironment interface {
	// Lookup returns the captured value. An empty value is distinct from an absent one.
	Lookup(key string) (string, bool)
}

const (
	// EnvCIMode names the explicit CI-mode flag.
	EnvCIMode = "EXA_CI_MODE"
	// EnvCI names the shared CI flag that applies when EnvCIMode is absent.
	EnvCI = "CI"
	// EnvTestMode names the test-mode flag.
	EnvTestMode = "EXA_TEST_MODE"
	// EnvTestCLIMode names the test CLI flag.
	EnvTestCLIMode = "EXA_TEST_CLI_MODE"
	// EnvStrictConfig names the strict-registration flag.
	EnvStrictConfig = "EXA_STRICT_CONFIG"
	// EnvConfigPath names the startup configuration path override.
	EnvConfigPath = "EXA_CONFIG_PATH"

	truthyCLIMode = "1"
	falseText     = "false"
)

// IsTestMode reports the pinned test-mode flags.
func IsTestMode(env BootEnvironment) bool {
	if env == nil {
		return false
	}
	if value, found := env.Lookup(EnvTestMode); found && isTruthyValue(value) {
		return true
	}
	value, found := env.Lookup(EnvTestCLIMode)
	return found && value == truthyCLIMode
}

// IsCIMode reports the pinned CI-mode flags. The explicit flag wins over the shared one.
func IsCIMode(env BootEnvironment) bool {
	if env == nil {
		return false
	}
	if value, found := env.Lookup(EnvCIMode); found {
		return isTruthyValue(value)
	}
	value, found := env.Lookup(EnvCI)
	return found && isTruthyValue(value)
}

// isTruthyValue reports the pinned truthy text. An absent or empty value is false.
func isTruthyValue(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return false
	}
	switch normalized {
	case "0", falseText, "no", "off":
		return false
	default:
		return true
	}
}
