package schemas

const (
	keyDebounceMs     = "debounce_ms"
	keyStabilityCheck = "stability_check"

	defaultWatcherDebounceMs = 200
	minWatcherDebounceMs     = 50
	maxWatcherDebounceMs     = 5000
)

// WatcherConfig holds the [watcher] configuration block.
type WatcherConfig struct {
	DebounceMs     float64
	StabilityCheck bool
}

func defaultWatcherConfig() WatcherConfig {
	return WatcherConfig{DebounceMs: defaultWatcherDebounceMs, StabilityCheck: true}
}

func decodeWatcherConfig(val Value, out WatcherConfig, base Path, issues []Issue) (WatcherConfig, []Issue) {
	kept, foundIssues := decodeObjectKeys(val, []string{keyDebounceMs, keyStabilityCheck}, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.DebounceMs, issues = optionalFloatDefault(
		kept, keyDebounceMs, out.DebounceMs, rangeFloat(minWatcherDebounceMs, maxWatcherDebounceMs), base, issues,
	)
	out.StabilityCheck, issues = optionalBool(kept, keyStabilityCheck, out.StabilityCheck, base, issues)
	return out, issues
}
