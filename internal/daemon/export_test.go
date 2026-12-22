package daemon

import (
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

// BuildRouteRequest exposes the package-level OpenRouter request builder to external daemon tests.
func BuildRouteRequest(
	cfg schemas.Config,
	plan l0.ProviderRoutePlan,
	routeID l0.RouteID,
	route l0.CompatibleRoute,
	req l0.RouteRequest,
	managedHop bool,
) (l0.CompatibleChatRequest, error) {
	return buildRouteRequest(cfg, plan, routeID, route, req, managedHop)
}
