package l1

import (
	"slices"
	"sync"
)

const (
	goMaxFileBytesDefault = 4 << 20
	goMaxFileBytesMin     = 1024
	goMaxFileBytesMax     = 32 << 20
)

// goOnlyConfigSettings returns the settings that the generated list does not have.
func goOnlyConfigSettings() []ConfigDefinition {
	return []ConfigDefinition{{
		Key:         "tools.max_file_bytes",
		Description: "Maximum bytes of one file that an execution tool reads or writes",
		Value:       NumberValue(goMaxFileBytesDefault),
		Min:         goMaxFileBytesMin,
		Max:         goMaxFileBytesMax,
		HasBounds:   true,
		Integer:     true,
		Swap:        SwapRestart,
		Sources:     SourceExplicitOverride,
	}}
}

// goIntegerSettings returns the keys of the generated list whose Go-only section decoder refuses a fraction. A
// stored fraction would stop each later start of the daemon.
func goIntegerSettings() []string {
	return []string{"react.max_tokens", "react.tool_result_history_max_chars"}
}

//nolint:gochecknoglobals // Immutable admin config registry initialized once.
var cachedAdminConfigRegistryWithGoOnly = sync.OnceValue(func() *ConfigRegistry {
	registry := NewConfigRegistry()
	for _, definition := range slices.Concat(adminConfigSettings(), goOnlyConfigSettings()) {
		definition.Integer = definition.Integer || slices.Contains(goIntegerSettings(), definition.Key)
		if err := registry.Register(definition); err != nil {
			panic("admin config settings: " + err.Error())
		}
	}
	return registry
})

// NewAdminConfigRegistryWithGoOnly returns the shared read-only registry of the kept settings plus the
// settings that only this implementation has.
func NewAdminConfigRegistryWithGoOnly() *ConfigRegistry {
	return cachedAdminConfigRegistryWithGoOnly()
}
