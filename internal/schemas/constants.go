package schemas

const (
	// Config keys.
	keyProfile               = "profile"
	keyEndpoint              = "endpoint"
	keyModel                 = "model"
	keyAllowInsecureLoopback = "allow_insecure_loopback"
	keySupportsToolChoice    = "supports_tool_choice"
	keyHeaders               = "headers"
	keyKeyEnv                = "key_env"
	keyMaxResponseBytes      = "max_response_bytes"
	keyProvider              = "provider"
	keyBaseURL               = "base_url"
	keyTimeoutMs             = "timeout_ms"
	keyMaxTokens             = "max_tokens"
	keyTemperature           = "temperature"
	keyCompatible            = "compatible"
	keyEnabled               = "enabled"
	keyMaxInputTokens        = "max_input_tokens"
	keyTool                  = "tool"
	keyEffort                = "effort"
	keyTransport             = "transport"
	keyModels                = "models"
	keyCatalog               = "catalog"
	keyBindings              = "bindings"
	keyReason                = "reason"
	keyKind                  = "kind"
	keyAIAnthropic           = "ai_anthropic"
	keyAIVertex              = "ai_vertex"
	keyAIOpenRouter          = "ai_openrouter"
	keyRouting               = "routing"
	manifestAgentRoleKey     = "agent_role"
	keyFastSlot              = "fast"
	keyVersion               = "version"
	keyMaxRequestBytes       = "max_request_bytes"
	keyMaxResponseCalls      = "max_response_calls"
	keyDefaultModel          = "default_model"
	keyFallbackChains        = "fallback_chains"

	// Defaults.
	defaultAgentModelName = "default"

	// Names.
	objectCollection = "object"
	listCollection   = "list"

	// Patterns.
	envVarNamePattern = `^[A-Z][A-Z0-9_]*$`

	// Messages.
	msgExpectedArray   = "expected array"
	msgExpectedNumber  = "expected number"
	msgExpectedInteger = "expected integer"
	msgMustNotBeEmpty  = "must not be empty"
	msgInvalidURL      = "invalid url"
	msgInvalidPattern  = "invalid string format"
	msgExpectedObject  = "expected object"
	msgExpectedString  = "expected string"
	msgExpectedBool    = "expected bool"

	// AI provider.
	defaultAITemperatureMax = 2.0
	defaultAITemperatureMin = 0.0

	// Numeric widths.
	maxSafeInteger = 1<<53 - 1
	floatBits      = 64
)

// Constants shared by two or more files in this package. See docs/style.md.
