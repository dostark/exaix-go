package main

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	mockGuidePath        = "../../docs/mock-provider.md"
	mockReasonType       = "MockReason"
	mockReplySource      = "../../internal/core/l0/mock_replay.go"
	mockFixtureSource    = "../../internal/core/l0/mock_fixture.go"
	mockGuidePrompt      = "Summarize the release notes."
	mockGuideFixtureName = "example.json"
	mockFixtureMarker    = `"promptHash"`
)

var (
	guideJSONBlock  = regexp.MustCompile("(?s)```json\n(.*?)```")
	guideMockReason = regexp.MustCompile("`(mock_[a-z_]+)`")
)

// TestMockProviderGuideExamples decodes the guide's examples and checks its reasons and defaults against the code.
func TestMockProviderGuideExamples(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(mockGuidePath)
	if err != nil {
		t.Fatal(err)
	}
	guide := string(data)
	assertMockGuideTOML(t, guide)
	assertMockGuideJSON(t, guide)
	assertMockGuideReasons(t, guide)
	stated := []string{
		"`" + leaf.DefaultMockStrategy + "`", "`" + leaf.DefaultMockModel + "`",
		"`" + l0.DefaultMockResponses()[0] + "`",
		"| `delay_ms` | " + strconv.Itoa(leaf.MockDelayMs) + " |",
		strconv.Itoa(leaf.MockInputTokens) + " input and " + strconv.Itoa(leaf.MockOutputTokens) + " output tokens",
		"`" + l0.ErrProviderUnsupported.Error() + "`", "`" + l0.ErrCaptureUnsupported.Error() + "`",
		"`" + l0.ErrCompatibleProfileMismatch.Error() + "`", "`" + l0.EventMockFixtureDrift + "`",
		"`" + string(leaf.ProviderErrorReason) + "`", "`" + string(leaf.ProviderCancelled) + "`",
		groupDigits(attempt.MaxCallSiteBytes),
		"at most " + groupDigits(platform.DefaultMockFixtureMaxFiles) + " entries",
		"Each fixture file holds at most " + mebibytes(platform.DefaultMockFixtureMaxBytes),
		"together at most " + mebibytes(platform.DefaultMockFixtureMaxTotalBytes),
		"`provider.selection` as a warning",
	}
	for _, text := range stated {
		if !strings.Contains(guide, text) {
			t.Errorf("guide does not state %q", text)
		}
	}
	for _, forbidden := range []string{"Phase ", "D-26", "TypeScript", "/home/"} {
		if strings.Contains(guide, forbidden) {
			t.Errorf("guide must not mention %q", forbidden)
		}
	}
}

// assertMockGuideTOML checks that every TOML example decodes and selects the mock without egress.
func assertMockGuideTOML(t *testing.T, guide string) {
	t.Helper()
	strategies := map[leaf.MockStrategy]bool{}
	for _, match := range guideTOMLBlock.FindAllStringSubmatch(guide, -1) {
		cfg, err := schemas.DecodeConfig([]byte(match[1]), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("guide example does not decode: %v\n%s", err, match[1])
		}
		selection, err := l0.ResolveProviderSelection(cfg.AI, l0.SelectionEnv{})
		if err != nil || selection.Provider != leaf.ProviderMock ||
			len(cfg.Security.Egress.Destinations)+len(cfg.System.AllowNet) != 0 {
			t.Errorf("guide example = %+v, %v\n%s", selection, err, match[1])
		}
		strategies[selection.EffectiveMockStrategy()] = true
	}
	if !strategies[leaf.MockStrategyRecorded] || !strategies[leaf.MockStrategySlow] {
		t.Errorf("guide examples select %v, want recorded and slow", strategies)
	}
}

// assertMockGuideJSON decodes the fixture and call-site examples and checks the fixture's prompt hash.
func assertMockGuideJSON(t *testing.T, guide string) {
	t.Helper()
	var fixtures, sites int
	for _, match := range guideJSONBlock.FindAllStringSubmatch(guide, -1) {
		if !strings.Contains(match[1], mockFixtureMarker) {
			if _, err := attempt.DecodeCallSite([]byte(match[1])); err != nil {
				t.Errorf("guide call site does not decode: %v\n%s", err, match[1])
			}
			sites++
			continue
		}
		fixture, err := l0.DecodeMockFixture([]byte(match[1]), mockGuideFixtureName)
		if err != nil {
			t.Fatalf("guide fixture does not decode: %v\n%s", err, match[1])
		}
		if fixture.PromptHash != l0.HashMockPrompt(mockGuidePrompt) || fixture.CallSite == nil ||
			!strings.Contains(guide, "`"+mockGuidePrompt+"`") ||
			!strings.HasPrefix(mockGuidePrompt, fixture.PromptPreview) {
			t.Errorf("guide fixture %+v does not match the prompt %q", fixture, mockGuidePrompt)
		}
		if err := l0.AssertExpectedInput(fixture, mockGuidePrompt, mockGuideFixtureName); err != nil {
			t.Errorf("guide fixture refuses its own prompt: %v", err)
		}
		fixtures++
	}
	if fixtures == 0 || sites == 0 {
		t.Errorf("guide has %d fixture and %d call-site examples, want both", fixtures, sites)
	}
}

// assertMockGuideReasons checks that the guide documents exactly the mock reasons that the daemon can produce.
func assertMockGuideReasons(t *testing.T, guide string) {
	t.Helper()
	declared := slices.Concat(
		declaredStringConstants(t, mockReplySource, mockReasonType),
		declaredStringConstants(t, mockFixtureSource, mockReasonType),
	)
	var documented []string
	for _, match := range guideMockReason.FindAllStringSubmatch(guide, -1) {
		if !slices.Contains(documented, match[1]) {
			documented = append(documented, match[1])
		}
	}
	reachable := []string{
		string(l0.MockReasonFailing), string(l0.MockReasonNoRecording), string(l0.MockReasonRecordedFailure),
		string(l0.MockReasonExpectationFailed), string(l0.MockReasonFixtureInvalid),
	}
	slices.Sort(documented)
	slices.Sort(reachable)
	if !slices.Equal(documented, reachable) {
		t.Errorf("guide documents %v, want the reasons the daemon produces %v", documented, reachable)
	}
	for _, reason := range documented {
		if !slices.Contains(declared, reason) {
			t.Errorf("documented reason %q is not a MockReason constant", reason)
		}
	}
}

// mebibytes writes a whole number of mebibytes as the guide states it.
func mebibytes(n int) string {
	return strconv.Itoa(n>>20) + " MiB"
}
