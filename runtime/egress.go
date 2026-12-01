package runtime

import (
	"fmt"
	"os"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
)

// loadEgress builds the network policy.
//
// A policy that cannot be parsed is a configuration error: refusing to start
// is better than running with the wrong reach.
func loadEgress(cfg *config.Config) (*egress.Policy, error) {
	if cfg == nil || !cfg.Egress.IsEnabled() {
		return nil, nil
	}
	policy, err := egress.New(egress.Options{
		Allow:   cfg.Egress.Allow,
		Deny:    cfg.Egress.Deny,
		Default: cfg.Egress.Default,
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "[egress] %s\n", policy.Describe())
	return policy, nil
}

// allowFetch adapts a policy into the fetcher's hook.
//
// A nil policy returns a nil hook, which the fetcher treats as "no check" —
// the same state as an empty rule set, and it keeps the hot path free of a
// callback that always succeeds.
func allowFetch(policy *egress.Policy) func(string) error {
	if policy == nil || !policy.Enabled() {
		return nil
	}
	return func(rawURL string) error {
		return policy.CheckURL(rawURL)
	}
}
