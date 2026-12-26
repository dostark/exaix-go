package l1

import "sync"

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

//nolint:gochecknoglobals // Immutable admin config registry initialized once.
var cachedAdminConfigRegistryWithGoOnly = sync.OnceValue(func() *ConfigRegistry {
	registry := NewConfigRegistry()
	if err := RegisterAdminConfigSettings(registry); err != nil {
		panic("admin config settings: " + err.Error())
	}
	for _, definition := range goOnlyConfigSettings() {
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
