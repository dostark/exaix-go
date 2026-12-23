package schemas

import (
	"maps"
	"sync"
)

// Decoder parses raw bytes under limits into a typed schema value.
type Decoder func(raw []byte, limits Limits) (any, error)

//nolint:gochecknoglobals // Immutable decoder registry initialized once.
var cachedDecoders = sync.OnceValue(func() map[string]Decoder {
	registry := make(map[string]Decoder)
	registerEnumDecoders(registry)
	registerProvingDecoders(registry)
	registerAIConfigDecoders(registry)
	registerBindingDecoders(registry)
	registerConfigDecoders(registry)
	registerSkillFolderDecoders(registry)
	registerSkillPinDecoders(registry)
	registerRuntimeSkillDecoders(registry)
	registerRequestDecoders(registry)
	registerRequestSpecificationDecoders(registry)
	registerRequestQualityDecoders(registry)
	registerRequestAnalysisDecoders(registry)
	registerPlanSchemaDecoders(registry)
	registerFactoryRequestDecoders(registry)
	registerChildDecisionDecoders(registry)
	registerBlueprintDecoders(registry)
	registerPortalVerificationDecoders(registry)
	registerPortalPermissionsDecoders(registry)
	registerMemoryBankDecoders(registry)
	return registry
})

// Decoders returns a copy of the cached registry of implemented schema decoders.
func Decoders() map[string]Decoder {
	return maps.Clone(cachedDecoders())
}
