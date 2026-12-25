package l1

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	effectIDPrefix    = "effect-"
	effectStepMarker  = "-step-"
	effectRoundMarker = "-round-"
	operationIDPrefix = "git-commit-"
)

// ErrInvalidEffectIdentity reports a refused effect or operation identity input.
var ErrInvalidEffectIdentity = errors.New("invalid_effect_identity")

// EffectID returns the round-scoped effect identity effect-<run-id>-step-<n>-round-<r>.
func EffectID(runID leaf.RunID, step, round int) (leaf.EffectID, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidEffectIdentity, err)
	}
	if step < 1 || round < 1 {
		return "", fmt.Errorf("%w: step and round must be positive", ErrInvalidEffectIdentity)
	}
	return leaf.ParseEffectID(fmt.Sprintf("%s%s%s%d%s%d",
		effectIDPrefix, runID, effectStepMarker, step, effectRoundMarker, round))
}

// OperationID returns the round-scoped operation identity git-commit-<run-id>-<n>-round-<r>.
func OperationID(runID leaf.RunID, step, round int) (leaf.OperationID, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidEffectIdentity, err)
	}
	if step < 1 || round < 1 {
		return "", fmt.Errorf("%w: step and round must be positive", ErrInvalidEffectIdentity)
	}
	return leaf.ParseOperationID(fmt.Sprintf("%s%s-%d%s%d",
		operationIDPrefix, runID, step, effectRoundMarker, round))
}

// ParseEffectID parses effect-<run-id>-step-<n>-round-<r> into its run, step and round.
//
//nolint:gocritic,revive // ID parsing returns run, step, round and error.
func ParseEffectID(id leaf.EffectID) (leaf.RunID, int, int, error) {
	raw := string(id)
	if _, err := leaf.ParseEffectID(raw); err != nil {
		return "", 0, 0, fmt.Errorf("%w: %w", ErrInvalidEffectIdentity, err)
	}
	rest, ok := strings.CutPrefix(raw, effectIDPrefix)
	if !ok {
		return "", 0, 0, fmt.Errorf("%w: missing effect prefix", ErrInvalidEffectIdentity)
	}
	roundIndex := strings.LastIndex(rest, effectRoundMarker)
	if roundIndex <= 0 {
		return "", 0, 0, fmt.Errorf("%w: missing round marker", ErrInvalidEffectIdentity)
	}
	stepPart := rest[:roundIndex]
	roundText := rest[roundIndex+len(effectRoundMarker):]
	stepIndex := strings.LastIndex(stepPart, effectStepMarker)
	if stepIndex <= 0 {
		return "", 0, 0, fmt.Errorf("%w: missing step marker", ErrInvalidEffectIdentity)
	}
	runText := stepPart[:stepIndex]
	stepText := stepPart[stepIndex+len(effectStepMarker):]
	runID, err := leaf.ParseRunID(runText)
	if err != nil {
		return "", 0, 0, fmt.Errorf("%w: %w", ErrInvalidEffectIdentity, err)
	}
	step, err := parsePositiveField(stepText)
	if err != nil {
		return "", 0, 0, err
	}
	round, err := parsePositiveField(roundText)
	if err != nil {
		return "", 0, 0, err
	}
	return runID, step, round, nil
}

func parsePositiveField(raw string) (int, error) {
	if raw == "" {
		return 0, fmt.Errorf("%w: empty number", ErrInvalidEffectIdentity)
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || strconv.Itoa(value) != raw {
		return 0, fmt.Errorf("%w: invalid number %q", ErrInvalidEffectIdentity, raw)
	}
	return value, nil
}
