package runtime

import (
	"fmt"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/config"
)

// loadGuard resolves the runtime's guard settings. An absent block
// means the production default (on); only an explicit enabled:false
// disables it.
func loadGuard(cfg *config.Config) (*agent.GuardOptions, error) {
	if cfg == nil {
		return nil, nil
	}
	guardConfig := config.GuardConfig{}
	if cfg.Guard != nil {
		guardConfig = *cfg.Guard
	}
	if !guardConfig.IsEnabled() {
		return nil, nil
	}
	if err := guardConfig.Validate(); err != nil {
		return nil, fmt.Errorf("guard: %w", err)
	}
	normalized := guardConfig.Normalize()
	return &agent.GuardOptions{
		RepeatWindow:    normalized.RepeatWindow,
		RepeatThreshold: normalized.RepeatThreshold,
		StallTurns:      normalized.StallTurns,
	}, nil
}
