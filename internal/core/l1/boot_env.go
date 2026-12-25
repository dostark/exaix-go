package l1

// BootEnvironment is the Layer 1 view of the allowlisted startup environment.
type BootEnvironment interface {
	// Lookup returns the captured value. An empty value is distinct from an absent one.
	Lookup(key string) (string, bool)
}

// EnvConfigPath names the startup configuration path override.
const EnvConfigPath = "EXA_CONFIG_PATH"
