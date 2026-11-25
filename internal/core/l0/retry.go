package l0

import (
	"fmt"
	"math"
	"slices"
)

// Retry policy bounds and defaults. They match the reference configuration schema.
const (
	retryMaxRetriesLimit      = 10
	retryInitialDelayMin      = 1
	retryInitialDelayMax      = 60000
	retryMaxDelayMin          = 1
	retryMaxDelayMax          = 300000
	retryMultiplierMin        = 1
	retryMultiplierMax        = 5
	retryTemperatureIncrMax   = 0.5
	retryMaxTemperatureLimit  = 2
	defaultRetryMaxRetries    = 3
	defaultRetryInitialDelay  = 1000
	defaultRetryMaxDelay      = 30000
	defaultRetryMultiplier    = 2
	defaultRetryJitter        = 0.1
	defaultRetryTemperatureUp = 0.1
	defaultRetryMaxTemp       = 1.0
	llmRetryJitter            = 0.2
	llmRetryMaxTemp           = 1.2
	apiRetryMaxRetries        = 5
	apiRetryInitialDelay      = 500
	apiRetryMaxDelay          = 60000
	apiRetryJitter            = 0.1
)

func defaultRetryableErrors() []string {
	return []string{
		"NetworkError", "TimeoutError", "RateLimitError", "InternalServerError",
		"ServiceUnavailableError", "GatewayTimeoutError",
	}
}

// RetryPolicyConfig is the configuration of exponential backoff with jitter. MaxRetries is a number, as in the
// reference, so a fraction is valid.
type RetryPolicyConfig struct {
	MaxRetries           float64  `json:"maxRetries"`
	InitialDelayMs       float64  `json:"initialDelayMs"`
	MaxDelayMs           float64  `json:"maxDelayMs"`
	BackoffMultiplier    float64  `json:"backoffMultiplier"`
	JitterFactor         float64  `json:"jitterFactor"`
	RetryableErrors      []string `json:"retryableErrors"`
	TemperatureIncrement float64  `json:"temperatureIncrement"`
	MaxTemperature       float64  `json:"maxTemperature"`
}

// PartialRetryPolicyConfig holds the fields that a caller sets. An unset field takes its default.
type PartialRetryPolicyConfig struct {
	MaxRetries           *float64  `json:"maxRetries,omitzero"`
	InitialDelayMs       *float64  `json:"initialDelayMs,omitzero"`
	MaxDelayMs           *float64  `json:"maxDelayMs,omitzero"`
	BackoffMultiplier    *float64  `json:"backoffMultiplier,omitzero"`
	JitterFactor         *float64  `json:"jitterFactor,omitzero"`
	RetryableErrors      *[]string `json:"retryableErrors,omitzero"`
	TemperatureIncrement *float64  `json:"temperatureIncrement,omitzero"`
	MaxTemperature       *float64  `json:"maxTemperature,omitzero"`
}

// RetryConfigError reports a retry policy field outside its allowed range.
type RetryConfigError struct {
	Field string
}

// Error names the field.
func (e *RetryConfigError) Error() string {
	return fmt.Sprintf("retry policy field %s is out of range", e.Field)
}

func orDefault(value *float64, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return *value
}

// NewRetryPolicyConfig fills the defaults of a partial configuration and checks every range.
func NewRetryPolicyConfig(partial PartialRetryPolicyConfig) (RetryPolicyConfig, error) {
	config := RetryPolicyConfig{
		MaxRetries:           orDefault(partial.MaxRetries, defaultRetryMaxRetries),
		InitialDelayMs:       orDefault(partial.InitialDelayMs, defaultRetryInitialDelay),
		MaxDelayMs:           orDefault(partial.MaxDelayMs, defaultRetryMaxDelay),
		BackoffMultiplier:    orDefault(partial.BackoffMultiplier, defaultRetryMultiplier),
		JitterFactor:         orDefault(partial.JitterFactor, defaultRetryJitter),
		RetryableErrors:      defaultRetryableErrors(),
		TemperatureIncrement: orDefault(partial.TemperatureIncrement, defaultRetryTemperatureUp),
		MaxTemperature:       orDefault(partial.MaxTemperature, defaultRetryMaxTemp),
	}
	if partial.RetryableErrors != nil {
		config.RetryableErrors = slices.Clone(*partial.RetryableErrors)
	}
	for _, check := range []struct {
		field    string
		value    float64
		min, max float64
	}{
		{"maxRetries", config.MaxRetries, 0, retryMaxRetriesLimit},
		{"initialDelayMs", config.InitialDelayMs, retryInitialDelayMin, retryInitialDelayMax},
		{"maxDelayMs", config.MaxDelayMs, retryMaxDelayMin, retryMaxDelayMax},
		{"backoffMultiplier", config.BackoffMultiplier, retryMultiplierMin, retryMultiplierMax},
		{"jitterFactor", config.JitterFactor, 0, 1},
		{"temperatureIncrement", config.TemperatureIncrement, 0, retryTemperatureIncrMax},
		{"maxTemperature", config.MaxTemperature, 0, retryMaxTemperatureLimit},
	} {
		if !(check.value >= check.min && check.value <= check.max) {
			return RetryPolicyConfig{}, &RetryConfigError{Field: check.field}
		}
	}
	return config, nil
}

func mustRetryConfig(partial PartialRetryPolicyConfig) RetryPolicyConfig {
	config, err := NewRetryPolicyConfig(partial)
	if err != nil {
		panic(err)
	}
	return config
}

// CreateRetryPolicy returns the default retry configuration.
func CreateRetryPolicy() RetryPolicyConfig { return mustRetryConfig(PartialRetryPolicyConfig{}) }

// CreateLLMRetryPolicy returns the retry configuration for model calls.
func CreateLLMRetryPolicy() RetryPolicyConfig {
	return mustRetryConfig(PartialRetryPolicyConfig{
		JitterFactor: new(llmRetryJitter), MaxTemperature: new(llmRetryMaxTemp),
	})
}

// CreateAPIRetryPolicy returns the retry configuration for API calls.
func CreateAPIRetryPolicy() RetryPolicyConfig {
	return mustRetryConfig(PartialRetryPolicyConfig{
		MaxRetries: new(float64(apiRetryMaxRetries)), InitialDelayMs: new(float64(apiRetryInitialDelay)),
		MaxDelayMs: new(float64(apiRetryMaxDelay)), JitterFactor: new(apiRetryJitter),
		TemperatureIncrement: new(0.0), MaxTemperature: new(0.0),
	})
}

// CalculateRetryDelay returns the delay in milliseconds before an attempt, with exponential backoff and jitter.
// The caller passes the jitter sample in [0, 1), so the result is a pure function.
func CalculateRetryDelay(config RetryPolicyConfig, attempt int, jitterSample float64) int64 {
	exponential := float64(config.InitialDelayMs * math.Pow(config.BackoffMultiplier, float64(attempt-1)))
	capped := math.Min(exponential, config.MaxDelayMs)
	jitter := float64(float64(capped*config.JitterFactor) * jitterSample)
	return int64(math.Floor(capped + jitter))
}

// RetryContext describes one retry that is about to wait.
type RetryContext struct {
	Attempt     int     `json:"attempt"`
	ElapsedMs   int64   `json:"elapsedMs"`
	Error       string  `json:"error"`
	DelayMs     int64   `json:"delayMs"`
	Temperature float64 `json:"temperature"`
}

// RetryAttempt records one attempt of a retried operation.
type RetryAttempt struct {
	Attempt     int     `json:"attempt"`
	Error       string  `json:"error"`
	ErrorType   string  `json:"errorType"`
	DelayMs     int64   `json:"delayMs"`
	Temperature float64 `json:"temperature"`
	Timestamp   string  `json:"timestamp"`
}

// RetryResult is the outcome of a retried operation. Error holds the message of the last error.
type RetryResult[T any] struct {
	Success       bool           `json:"success"`
	Value         *T             `json:"value,omitzero"`
	Error         *string        `json:"error,omitzero"`
	TotalAttempts int            `json:"totalAttempts"`
	TotalTimeMs   int64          `json:"totalTimeMs"`
	RetryHistory  []RetryAttempt `json:"retryHistory"`
}
