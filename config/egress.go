package config

import "strings"

// EgressConfig limits which hosts the network tools may reach.
//
// It is empty by default: a developer machine is meant to fetch the internet,
// and a policy that silently blocks documentation would be turned off rather
// than tuned. An organisation sets `default: deny` plus an allowlist, and the
// same rules cover webfetch, redirects and knowledge-base ingestion.
type EgressConfig struct {
	// Allow lists permitted domains. A leading "*." matches subdomains.
	Allow []string `json:"allow,omitempty"`
	// Deny lists refused domains; a deny rule beats an allow rule.
	Deny []string `json:"deny,omitempty"`
	// Default is "allow" (unset) or "deny".
	Default string `json:"default,omitempty"`
}

// IsEnabled reports whether any rule is configured.
func (c *EgressConfig) IsEnabled() bool {
	if c == nil {
		return false
	}
	return len(c.Allow) > 0 || len(c.Deny) > 0 || strings.EqualFold(strings.TrimSpace(c.Default), "deny")
}

// Merge overlays a profile's block on the global one.
func (c *EgressConfig) Merge(over *EgressConfig) *EgressConfig {
	if over == nil {
		return c
	}
	merged := EgressConfig{}
	if c != nil {
		merged = *c
	}
	if len(over.Allow) > 0 {
		merged.Allow = append([]string{}, over.Allow...)
	}
	if len(over.Deny) > 0 {
		merged.Deny = append([]string{}, over.Deny...)
	}
	if strings.TrimSpace(over.Default) != "" {
		merged.Default = over.Default
	}
	return &merged
}
