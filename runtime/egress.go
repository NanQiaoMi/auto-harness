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

// startPluginEgress starts the loopback proxy that plugin child processes
// are pointed at, and returns the environment that points them there.
//
// A child process cannot be given a callback, only environment variables,
// so the policy has to become something the child's HTTP client connects
// to. The proxy applies the same rules as the web tools; a refused
// destination never reaches a socket.
//
// With no policy the result is (nil, nil, nil): an unconfigured harness
// must not inject a proxy that enforces nothing, because it would break a
// child's traffic while implying a constraint that is not there. When the
// proxy cannot listen, the error fails the run — a policy that silently
// stopped covering plugins would be worse than no policy.
func startPluginEgress(policy *egress.Policy) (*egress.Proxy, map[string]string, error) {
	if policy == nil || !policy.Enabled() {
		return nil, nil, nil
	}
	proxy := egress.NewProxy(policy)
	if err := proxy.Start(); err != nil {
		return nil, nil, fmt.Errorf("plugin egress proxy: %w", err)
	}
	fmt.Fprintf(os.Stderr, "[egress] plugin proxy %s (%s)\n", proxy.URL(), egress.CurrentConfinement().Describe())
	return proxy, proxy.Env(), nil
}
