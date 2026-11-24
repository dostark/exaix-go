package schemas

const (
	keyCheckTimeoutMs        = "check_timeout_ms"
	keyCacheTTLms            = "cache_ttl_ms"
	keyPollIntervalMs        = "poll_interval_ms"
	keyMemoryWarnPercent     = "memory_warn_percent"
	keyMemoryCriticalPercent = "memory_critical_percent"

	defaultHealthCheckTimeoutMs  = 30000
	minHealthCheckTimeoutMs      = 1000
	maxHealthCheckTimeoutMs      = 300000
	defaultHealthCacheTTLms      = 300000
	minHealthCacheTTLms          = 1000
	maxHealthCacheTTLms          = 3600000
	defaultHealthPollIntervalMs  = 60000
	defaultMemoryWarnPercent     = 80
	defaultMemoryCriticalPercent = 95
	minHealthMemoryPercent       = 1
	maxHealthMemoryPercent       = 99
)

// HealthConfig holds the [health] configuration block.
type HealthConfig struct {
	CheckTimeoutMs        float64
	CacheTTLms            float64
	PollIntervalMs        int
	MemoryWarnPercent     float64
	MemoryCriticalPercent float64
}

func defaultHealthConfig() HealthConfig {
	return HealthConfig{
		CheckTimeoutMs: defaultHealthCheckTimeoutMs, CacheTTLms: defaultHealthCacheTTLms,
		PollIntervalMs: defaultHealthPollIntervalMs, MemoryWarnPercent: defaultMemoryWarnPercent,
		MemoryCriticalPercent: defaultMemoryCriticalPercent,
	}
}

func decodeHealthConfig(val Value, out HealthConfig, base Path, issues []Issue) (HealthConfig, []Issue) {
	known := []string{
		keyCheckTimeoutMs, keyCacheTTLms, keyPollIntervalMs, keyMemoryWarnPercent, keyMemoryCriticalPercent,
	}
	kept, foundIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.CheckTimeoutMs, issues = optionalFloatDefault(
		kept, keyCheckTimeoutMs, out.CheckTimeoutMs,
		rangeFloat(minHealthCheckTimeoutMs, maxHealthCheckTimeoutMs), base, issues,
	)
	out.CacheTTLms, issues = optionalFloatDefault(
		kept, keyCacheTTLms, out.CacheTTLms, rangeFloat(minHealthCacheTTLms, maxHealthCacheTTLms), base, issues,
	)
	out.PollIntervalMs, issues = optionalIntDefault(
		kept, keyPollIntervalMs, out.PollIntervalMs, minInt(1), base, issues,
	)
	bounds := rangeFloat(minHealthMemoryPercent, maxHealthMemoryPercent)
	out.MemoryWarnPercent, issues = optionalFloatDefault(
		kept, keyMemoryWarnPercent, out.MemoryWarnPercent, bounds, base, issues,
	)
	out.MemoryCriticalPercent, issues = optionalFloatDefault(
		kept, keyMemoryCriticalPercent, out.MemoryCriticalPercent, bounds, base, issues,
	)
	return out, issues
}
