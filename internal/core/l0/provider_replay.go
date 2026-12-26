package l0

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

// RouteReplay maps the selected provider route to its planning tool replay mode.
func RouteReplay(selection ProviderSelection) ReplayMode {
	switch selection.Provider {
	case leaf.ProviderMock:
		return ReplayGroupedRound
	case leaf.ProviderOpenAIChat:
		return ReplayNativeConversation
	case leaf.ProviderOpenRouter:
		capability, ok := DefaultOpenRouterCapabilities().Lookup(selection.Model)
		if ok && !capability.SupportsTools() {
			return ""
		}
		return ReplayNativeConversation
	default:
		return ""
	}
}
