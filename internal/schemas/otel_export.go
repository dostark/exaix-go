package schemas

const (
	// Config keys.
	keyDestinationScheme = "destination_scheme"
	keyDestinationHost   = "destination_host"
	keyDestinationPort   = "destination_port"
	keyRecordCount       = "record_count"
	keySpanCount         = "span_count"
	keyDurationMsSnake   = "duration_ms"
	keyRetryCount        = "retry_count"
	keyErrorCode         = "error_code"

	// Bounds.
	maxOtelHostChars      = 253
	maxOtelPort           = 65535
	maxOtelErrorCodeChars = 128
)

// OtelExportScheme is the transport scheme for an OTel export destination.
type OtelExportScheme string

// OtelExportScheme values are the closed set of OTel export schemes.
const (
	OtelExportSchemeHTTP  OtelExportScheme = "http"
	OtelExportSchemeHTTPS OtelExportScheme = "https"
)

// ParseOtelExportScheme validates an OtelExportScheme string.
func ParseOtelExportScheme(raw string) (OtelExportScheme, error) {
	return parseLocalEnum("otel export scheme", raw, OtelExportSchemeHTTP, OtelExportSchemeHTTPS)
}

// OtelExportStartedPayload is the privacy-safe audit payload for a started OTel export.
type OtelExportStartedPayload struct {
	DestinationScheme OtelExportScheme
	DestinationHost   string
	DestinationPort   int
	RecordCount       int
}

// OtelExportCompletedPayload is the privacy-safe audit payload for a completed OTel export.
type OtelExportCompletedPayload struct {
	OtelExportStartedPayload
	SpanCount  int
	DurationMs float64
	RetryCount int
}

// OtelExportFailedPayload is the privacy-safe audit payload for a failed OTel export.
type OtelExportFailedPayload struct {
	OtelExportStartedPayload
	DurationMs float64
	ErrorCode  string
	RetryCount int
}

func registerOtelExportDecoders(registry map[string]Decoder) {
	registry["otel_export.OtelExportStartedPayloadSchema"] = structuredDecoder(decodeOtelExportStartedValue)
	registry["otel_export.OtelExportCompletedPayloadSchema"] = structuredDecoder(decodeOtelExportCompletedValue)
	registry["otel_export.OtelExportFailedPayloadSchema"] = structuredDecoder(decodeOtelExportFailedValue)
}

func otelDestinationKeys() []string {
	return []string{keyDestinationScheme, keyDestinationHost, keyDestinationPort, keyRecordCount}
}

func decodeOtelDestinationFields(
	kept map[string]Value,
	base Path,
	issues []Issue,
) (OtelExportStartedPayload, []Issue) {
	var out OtelExportStartedPayload
	out.DestinationScheme, issues = requireEnum(kept, keyDestinationScheme, ParseOtelExportScheme, base, issues)
	out.DestinationHost, issues = requireBounded(kept, keyDestinationHost, 1, maxOtelHostChars, base, issues)
	out.DestinationPort, issues = requireIntBounded(
		kept, keyDestinationPort, rangeInt(1, maxOtelPort), base, issues,
	)
	out.RecordCount, issues = requireIntBounded(kept, keyRecordCount, minInt(0), base, issues)
	return out, issues
}

func decodeOtelExportStartedValue(val Value, base Path) (OtelExportStartedPayload, error) {
	kept, issues := decodeObjectKeys(val, otelDestinationKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return OtelExportStartedPayload{}, &ValidationError{Issues: issues}
	}
	out, issues := decodeOtelDestinationFields(kept, base, issues)
	if len(issues) > 0 {
		return OtelExportStartedPayload{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeOtelExportCompletedValue(val Value, base Path) (OtelExportCompletedPayload, error) {
	known := append(otelDestinationKeys(), keySpanCount, keyDurationMsSnake, keyRetryCount)
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return OtelExportCompletedPayload{}, &ValidationError{Issues: issues}
	}
	var out OtelExportCompletedPayload
	out.OtelExportStartedPayload, issues = decodeOtelDestinationFields(kept, base, issues)
	out.SpanCount, issues = requireIntBounded(kept, keySpanCount, minInt(0), base, issues)
	out.DurationMs, issues = requireFloatBounded(kept, keyDurationMsSnake, minFloat(0), base, issues)
	out.RetryCount, issues = requireIntBounded(kept, keyRetryCount, minInt(0), base, issues)
	if len(issues) > 0 {
		return OtelExportCompletedPayload{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeOtelExportFailedValue(val Value, base Path) (OtelExportFailedPayload, error) {
	known := append(otelDestinationKeys(), keyDurationMsSnake, keyErrorCode, keyRetryCount)
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return OtelExportFailedPayload{}, &ValidationError{Issues: issues}
	}
	var out OtelExportFailedPayload
	out.OtelExportStartedPayload, issues = decodeOtelDestinationFields(kept, base, issues)
	out.DurationMs, issues = requireFloatBounded(kept, keyDurationMsSnake, minFloat(0), base, issues)
	out.ErrorCode, issues = requireBounded(kept, keyErrorCode, 1, maxOtelErrorCodeChars, base, issues)
	out.RetryCount, issues = requireIntBounded(kept, keyRetryCount, minInt(0), base, issues)
	if len(issues) > 0 {
		return OtelExportFailedPayload{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
