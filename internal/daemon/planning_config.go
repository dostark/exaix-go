package daemon

import (
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

// PlanningConfigSnapshot is one accepted planning configuration and its generation.
type PlanningConfigSnapshot struct {
	Config     schemas.Config
	Generation string
}

// PlanningConfigSource supplies the current planning snapshot.
type PlanningConfigSource interface {
	Current() PlanningConfigSnapshot
}

type staticPlanningConfig struct {
	snapshot PlanningConfigSnapshot
}

// NewStaticPlanningConfig wraps one startup snapshot as a planning configuration source.
func NewStaticPlanningConfig(initial l1.StartupConfig) PlanningConfigSource {
	return staticPlanningConfig{
		snapshot: PlanningConfigSnapshot{Config: initial.Config, Generation: initial.Generation},
	}
}

func (s staticPlanningConfig) Current() PlanningConfigSnapshot { return s.snapshot }
