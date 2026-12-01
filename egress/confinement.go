package egress

import (
	"fmt"
	"runtime"
)

// Confinement describes how far a platform can keep a child process's
// traffic inside a policy.
//
// The proxy environment is available everywhere, but it is a request to
// the child, not a boundary: a runtime that ignores it makes a direct
// connection. Only an operating-system sandbox can refuse a socket the
// child opens itself, and only macOS (Seatbelt) and Linux (Landlock plus
// seccomp) have one in this harness. Windows has no OS confinement, and
// the doctor says so instead of implying coverage that does not exist.
type Confinement struct {
	// Platform is the operating system as runtime.GOOS spells it.
	Platform string
	// ProxyEnv reports whether a child can be pointed at the policy
	// proxy through HTTP_PROXY/HTTPS_PROXY/ALL_PROXY.
	ProxyEnv bool
	// Kernel names the mechanism that can refuse every socket a child
	// opens, or "" when the platform has none.
	Kernel string
	// PerHost reports whether the kernel mechanism can permit specific
	// destinations rather than refusing all network. No platform here
	// can, so a sandboxed child's policy is all-or-nothing.
	PerHost bool
}

// CurrentConfinement returns this host's confinement.
func CurrentConfinement() Confinement {
	return confinementFor(runtime.GOOS)
}

// confinementFor maps an operating system to its confinement. It is
// separate from CurrentConfinement so the doctor's wording can be tested
// for every platform, not only the one running the test.
func confinementFor(goos string) Confinement {
	confinement := Confinement{Platform: goos, ProxyEnv: true}
	switch goos {
	case "darwin":
		confinement.Kernel = "seatbelt"
	case "linux":
		confinement.Kernel = "landlock+seccomp"
	}
	return confinement
}

// Enforced reports whether the platform can stop a child that ignores
// the proxy environment.
func (c Confinement) Enforced() bool { return c.Kernel != "" }

// Describe renders the coverage in one line for the doctor and the
// plugin listing.
func (c Confinement) Describe() string {
	if c.Enforced() {
		return fmt.Sprintf(
			"%s: proxy env for HTTP(S) clients; %s can deny every network syscall of a sandboxed child (no per-domain rule)",
			c.Platform, c.Kernel)
	}
	return fmt.Sprintf(
		"%s: proxy env only; no OS network confinement, so a plugin that ignores HTTP_PROXY/HTTPS_PROXY is unbounded",
		c.Platform)
}
