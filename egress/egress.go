// Package egress decides which hosts the harness may talk to.
//
// A coding agent with a fetch tool can reach anything. On a laptop that is the
// point; in an organisation, or with a model that just read a page suggesting
// it fetch something else, "anything" is the risk. The policy is a domain
// allowlist with three answers — allow, deny, or fall back to the default —
// and it is consulted on every URL, including each redirect hop.
//
// It is deliberately about names, not addresses: the address checks (loopback,
// link-local, cloud metadata) belong to the web fetcher, which owns that
// problem. A policy that is empty is not a policy: silence means "no rule",
// and the default decides.
//
// The same policy covers more than the fetch tool: the MCP HTTP transport
// checks it before every request and every dial, and a plugin child process
// is pointed at a loopback proxy that answers with it (see Proxy), because a
// subprocess can be handed an address but not a callback.
package egress

import (
	"fmt"
	"strings"
)

// Default actions.
const (
	// ActionAllow lets a host through.
	ActionAllow = "allow"
	// ActionDeny refuses a host.
	ActionDeny = "deny"
)

// Rule is one domain pattern.
//
// Patterns are domain names. A leading `*.` matches exactly one or more
// subdomains (`*.example.com` matches `api.example.com` but not
// `example.com`); anything else matches exactly. A `*.` prefix on the left of
// a literal is the only wildcard: egress policy is about destinations, and
// pattern languages invite mistakes.
type Rule struct {
	// Pattern is the domain pattern as written.
	Pattern string
	// Action is allow or deny.
	Action string
}

// Policy is one resolved rule set.
type Policy struct {
	allow   []string
	deny    []string
	def     string
	enabled bool
}

// Options describes a policy.
type Options struct {
	// Allow lists domains that are always permitted.
	Allow []string
	// Deny lists domains that are never permitted. A deny rule wins over
	// an allow rule, so a broad allowlist cannot accidentally re-open a
	// blocked host.
	Deny []string
	// Default is the answer for a host that matches neither list:
	// ActionAllow (the default) or ActionDeny (deny everything except the
	// allowlist).
	Default string
}

// New builds a policy.
//
// An empty policy (no rules, default allow) is reported as disabled: callers
// use that to skip the checks entirely and to say "unrestricted" honestly.
func New(opts Options) (*Policy, error) {
	policy := &Policy{def: strings.ToLower(strings.TrimSpace(opts.Default))}
	if policy.def == "" {
		policy.def = ActionAllow
	}
	if policy.def != ActionAllow && policy.def != ActionDeny {
		return nil, fmt.Errorf("egress: default must be %q or %q", ActionAllow, ActionDeny)
	}
	for _, raw := range opts.Allow {
		pattern, err := normalizePattern(raw)
		if err != nil {
			return nil, err
		}
		policy.allow = append(policy.allow, pattern)
	}
	for _, raw := range opts.Deny {
		pattern, err := normalizePattern(raw)
		if err != nil {
			return nil, err
		}
		policy.deny = append(policy.deny, pattern)
	}
	policy.enabled = len(policy.allow) > 0 || len(policy.deny) > 0 || policy.def == ActionDeny
	return policy, nil
}

// normalizePattern lowercases and validates one pattern.
func normalizePattern(raw string) (string, error) {
	pattern := strings.ToLower(strings.TrimSpace(raw))
	if pattern == "" {
		return "", fmt.Errorf("egress: an empty domain pattern is not allowed")
	}
	if strings.ContainsAny(pattern, " /@") {
		return "", fmt.Errorf("egress: %q is not a domain pattern (no scheme, path or user)", raw)
	}
	pattern = strings.TrimPrefix(pattern, ".")
	// A port in a pattern is a user slip, not a feature: policy is about
	// destinations, and the same host on another port is the same host.
	pattern = normalizeHost(pattern)
	if strings.Contains(pattern, "*") && !strings.HasPrefix(pattern, "*.") {
		return "", fmt.Errorf("egress: %q: the only wildcard is a leading \"*.\"", raw)
	}
	trimmed := strings.TrimPrefix(pattern, "*.")
	if trimmed == "" || strings.Contains(trimmed, "*") {
		return "", fmt.Errorf("egress: %q is not a valid domain pattern", raw)
	}
	return pattern, nil
}

// Enabled reports whether the policy has any rule or a deny default.
func (p *Policy) Enabled() bool {
	return p != nil && p.enabled
}

// Allow reports whether one host may be reached.
func (p *Policy) Allow(host string) bool {
	return p.Check(host) == nil
}

// Check decides one host.
//
// The error names the rule that decided, so a refusal in a log line says
// which allow/deny entry to change. A host the default refuses has no
// rule pattern; the message says the default decided instead of inventing
// one.
func (p *Policy) Check(host string) error {
	if p == nil || !p.enabled {
		return nil
	}
	name := normalizeHost(host)
	if name == "" {
		return fmt.Errorf("egress: an empty host cannot be checked")
	}
	rule, matched := p.Match(name)
	switch {
	case matched && rule.Action == ActionDeny:
		return fmt.Errorf("egress: %s is denied by rule %q", name, rule.Pattern)
	case matched:
		return nil
	}
	if p.def == ActionDeny {
		return fmt.Errorf("egress: %s is not in the allowlist (default deny)", name)
	}
	return nil
}

// Match returns the rule that decides a host.
//
// matched is false when no rule applies and the policy's default decides;
// the returned rule then carries the default action and an empty pattern.
// A deny rule is reported before an allow rule, which is the same
// precedence Check applies.
func (p *Policy) Match(host string) (Rule, bool) {
	if p == nil || !p.enabled {
		return Rule{}, false
	}
	name := normalizeHost(host)
	for _, pattern := range p.deny {
		if match(pattern, name) {
			return Rule{Pattern: pattern, Action: ActionDeny}, true
		}
	}
	for _, pattern := range p.allow {
		if match(pattern, name) {
			return Rule{Pattern: pattern, Action: ActionAllow}, true
		}
	}
	return Rule{Action: p.def}, false
}

// CheckURL decides the host of a URL.
func (p *Policy) CheckURL(rawURL string) error {
	if p == nil || !p.enabled {
		return nil
	}
	host := HostOf(rawURL)
	if host == "" {
		return fmt.Errorf("egress: %q has no host", rawURL)
	}
	return p.Check(host)
}

// CheckHostPort decides a dial target such as "api.example.com:443" or a
// bare host.
//
// It is the same decision Check makes; the separate name says the caller
// is about to open a connection. A target without an identifiable host is
// refused: a policy that cannot name the destination cannot allow it.
func (p *Policy) CheckHostPort(address string) error {
	if p == nil || !p.enabled {
		return nil
	}
	host := normalizeHost(address)
	if host == "" {
		return fmt.Errorf("egress: %q has no host", address)
	}
	return p.Check(host)
}

// DialControl is a guard for a dialer: it receives the network and the
// host:port a connection is about to reach.
type DialControl func(network, address string) error

// DialControl returns the guard for the policy, or nil when the policy is
// disabled.
//
// One guard is shared by the MCP HTTP transport, its redirect hops and
// the plugin proxy, so there is exactly one place that decides whether an
// address may be reached. Returning nil for a disabled policy keeps the
// hot path free of a callback that always succeeds, the same convention
// the fetcher's allow hook uses.
func (p *Policy) DialControl() DialControl {
	if p == nil || !p.enabled {
		return nil
	}
	return func(network, address string) error {
		return p.CheckHostPort(address)
	}
}

// Describe renders the policy for a report or a log line.
func (p *Policy) Describe() string {
	if p == nil || !p.enabled {
		return "unrestricted"
	}
	return fmt.Sprintf("default=%s allow=[%s] deny=[%s]",
		p.def, strings.Join(p.allow, " "), strings.Join(p.deny, " "))
}

// Rules returns the configured rules, for a report.
func (p *Policy) Rules() []Rule {
	if p == nil {
		return nil
	}
	rules := make([]Rule, 0, len(p.allow)+len(p.deny))
	for _, pattern := range p.allow {
		rules = append(rules, Rule{Pattern: pattern, Action: ActionAllow})
	}
	for _, pattern := range p.deny {
		rules = append(rules, Rule{Pattern: pattern, Action: ActionDeny})
	}
	return rules
}

// match implements the pattern rule.
func match(pattern, host string) bool {
	if suffix, ok := strings.CutPrefix(pattern, "*."); ok {
		// A wildcard matches at least one label: *.example.com does not
		// match example.com, which is what people mean by "subdomains".
		return strings.HasSuffix(host, "."+suffix) && len(host) > len(suffix)+1
	}
	return host == pattern
}

// HostOf extracts a lowercase host from a URL or a host:port pair.
func HostOf(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	if strings.Contains(value, "://") {
		if index := strings.Index(value, "://"); index >= 0 {
			value = value[index+3:]
		}
	}
	if index := strings.IndexAny(value, "/?#"); index >= 0 {
		value = value[:index]
	}
	if at := strings.LastIndex(value, "@"); at >= 0 {
		value = value[at+1:]
	}
	return normalizeHost(value)
}

// normalizeHost lowercases and strips a port and brackets.
func normalizeHost(host string) string {
	value := strings.TrimSpace(host)
	// A bracketed IPv6 literal may carry a port: [::1] or [::1]:8080.
	if strings.HasPrefix(value, "[") {
		if end := strings.Index(value, "]"); end > 0 {
			value = value[1:end]
		}
	} else if strings.Count(value, ":") == 1 {
		// Exactly one colon is host:port; two or more is a bare IPv6
		// address, which has no port to strip.
		if index := strings.LastIndex(value, ":"); index > 0 {
			value = value[:index]
		}
	}
	return strings.TrimSuffix(strings.ToLower(value), ".")
}
