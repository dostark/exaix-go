package schemas

const (
	// Config keys.
	keyProtocol   = "protocol"
	keyHeadersEnv = "headers_env"

	// Defaults.
	defaultOtelEndpoint   = "http://127.0.0.1:4318/v1/traces"
	defaultOtelProtocol   = "http/json"
	defaultOtelHeadersEnv = "OTEL_EXPORTER_OTLP_HEADERS"

	// Patterns.
	otelHeadersEnvPattern = `^[A-Z_][A-Z0-9_]*$`

	// OpenTelemetry export.
	defaultOtelMaxBytes  = 4194304.0
	defaultOtelTimeoutMs = 10000.0
)

// OtelExportConfig holds additive OTLP snapshot exporter configuration.
type OtelExportConfig struct {
	Endpoint         string
	Protocol         string
	TimeoutMs        float64
	MaxRequestBytes  float64
	MaxResponseBytes float64
	HeadersEnv       string
}

func decodeOtelExportConfigValue(val Value, base Path) (OtelExportConfig, error) {
	known := []string{
		keyEndpoint, keyProtocol, keyTimeoutMs,
		keyMaxRequestBytes, keyMaxResponseBytes, keyHeadersEnv,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return OtelExportConfig{}, &ValidationError{Issues: issues}
	}
	out := defaultOtelExportConfig()
	out.Endpoint, issues = optionalStringDefault(kept, keyEndpoint, out.Endpoint, base, issues)
	if !isValidURL(out.Endpoint) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyEndpoint)), Code: IssueInvalidString, Message: msgInvalidURL,
		})
	}
	out.Protocol, issues = optionalStringDefault(kept, keyProtocol, out.Protocol, base, issues)
	if out.Protocol != defaultOtelProtocol {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyProtocol)), Code: IssueInvalidValue, Message: "expected " + defaultOtelProtocol,
		})
	}
	out.TimeoutMs, issues = optionalFloatDefault(kept, keyTimeoutMs, out.TimeoutMs, minFloat(1), base, issues)
	out.MaxRequestBytes, issues = optionalFloatDefault(
		kept, keyMaxRequestBytes, out.MaxRequestBytes, rangeFloat(1, defaultOtelMaxBytes), base, issues,
	)
	out.MaxResponseBytes, issues = optionalFloatDefault(
		kept, keyMaxResponseBytes, out.MaxResponseBytes, minFloat(1), base, issues,
	)
	out.HeadersEnv, issues = optionalStringDefault(kept, keyHeadersEnv, out.HeadersEnv, base, issues)
	if !matchesPattern(otelHeadersEnvPattern, out.HeadersEnv) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyHeadersEnv)), Code: IssueInvalidString, Message: msgInvalidPattern,
		})
	}
	if len(issues) > 0 {
		return OtelExportConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func defaultOtelExportConfig() OtelExportConfig {
	return OtelExportConfig{
		Endpoint:         defaultOtelEndpoint,
		Protocol:         defaultOtelProtocol,
		TimeoutMs:        defaultOtelTimeoutMs,
		MaxRequestBytes:  defaultOtelMaxBytes,
		MaxResponseBytes: defaultOtelMaxBytes,
		HeadersEnv:       defaultOtelHeadersEnv,
	}
}
