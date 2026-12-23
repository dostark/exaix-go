package l0

import (
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestRouteReplayMatchesProviderMetadata(t *testing.T) {
	cases := []struct {
		name      string
		selection ProviderSelection
		want      ReplayMode
	}{
		{
			name: "mock grouped replay", selection: ProviderSelection{Provider: leaf.ProviderMock},
			want: ReplayGroupedRound,
		},
		{
			name:      "openai chat native conversation",
			selection: ProviderSelection{Provider: leaf.ProviderOpenAIChat},
			want:      ReplayNativeConversation,
		},
		{
			name: "anthropic has no replay mode", selection: ProviderSelection{Provider: leaf.ProviderAnthropic},
			want: "",
		},
		{name: "openai has no replay mode yet", selection: ProviderSelection{Provider: leaf.ProviderOpenAI}, want: ""},
		{name: "zero selection", selection: ProviderSelection{}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RouteReplay(tc.selection); got != tc.want {
				t.Fatalf("RouteReplay(%+v) = %q, want %q", tc.selection, got, tc.want)
			}
		})
	}
}

func TestRouteReplayOpenRouterEligibility(t *testing.T) {
	cases := []struct {
		name       string
		model      string
		wantReplay ReplayMode
	}{
		{name: "default model lists tools", model: "openai/gpt-4o-mini", wantReplay: ReplayNativeConversation},
		{name: "qwen lists tools", model: "qwen/qwen3.7-flash", wantReplay: ReplayNativeConversation},
		{name: "no tools capability", model: "nvidia/switchyard", wantReplay: ""},
		{
			name:       "unknown model defaults to native tools",
			model:      "nobody/no-such-model",
			wantReplay: ReplayNativeConversation,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			selection := ProviderSelection{Provider: leaf.ProviderOpenRouter, Model: tc.model}
			if got := RouteReplay(selection); got != tc.wantReplay {
				t.Fatalf("RouteReplay(%+v) = %q, want %q", selection, got, tc.wantReplay)
			}
		})
	}
}
