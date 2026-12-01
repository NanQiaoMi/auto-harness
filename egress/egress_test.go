package egress

import (
	"strings"
	"testing"
)

func TestDefaultPolicyIsUnrestricted(t *testing.T) {
	policy, err := New(Options{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if policy.Enabled() {
		t.Fatal("an empty policy is not a policy")
	}
	if err := policy.Check("anything.example"); err != nil {
		t.Fatalf("check: %v", err)
	}
	if policy.Describe() != "unrestricted" {
		t.Fatalf("describe = %q", policy.Describe())
	}
}

func TestAllowListOnlyPolicy(t *testing.T) {
	policy, err := New(Options{
		Allow:   []string{"Example.COM", "*.docs.example.com", "api.internal:8443"},
		Default: ActionDeny,
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	for _, host := range []string{"example.com", "EXAMPLE.com", "a.docs.example.com", "a.b.docs.example.com", "api.internal"} {
		if err := policy.Check(host); err != nil {
			t.Fatalf("%s should be allowed: %v", host, err)
		}
	}
	for _, host := range []string{"evil.com", "docs.example.com", "notexample.com", "example.com.evil.com"} {
		if err := policy.Check(host); err == nil {
			t.Fatalf("%s should be denied", host)
		}
	}
}

func TestDenyWinsOverAllow(t *testing.T) {
	policy, err := New(Options{Allow: []string{"*.example.com"}, Deny: []string{"secret.example.com"}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := policy.Check("api.example.com"); err != nil {
		t.Fatalf("api should be allowed: %v", err)
	}
	if err := policy.Check("secret.example.com"); err == nil {
		t.Fatal("a deny rule must beat an allow rule")
	}
	// The default is allow, so an unrelated host still passes.
	if err := policy.Check("elsewhere.test"); err != nil {
		t.Fatalf("default allow: %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	policy, err := New(Options{Allow: []string{"example.com"}, Default: ActionDeny})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := policy.CheckURL("https://example.com/path?q=1"); err != nil {
		t.Fatalf("check: %v", err)
	}
	if err := policy.CheckURL("https://user:pass@evil.test/x"); err == nil {
		t.Fatal("a different host must be denied")
	}
	if err := policy.CheckURL("not a url"); err == nil {
		t.Fatal("a URL without a host must be denied")
	}
}

func TestInvalidRulesAreRejected(t *testing.T) {
	cases := []Options{
		{Allow: []string{""}},
		{Allow: []string{"https://example.com"}},
		{Allow: []string{"example.com/path"}},
		{Allow: []string{"foo.*.com"}},
		{Deny: []string{"*"}},
		{Default: "maybe"},
	}
	for index, opts := range cases {
		if _, err := New(opts); err == nil {
			t.Fatalf("case %d should be rejected: %+v", index, opts)
		}
	}
}

func TestHostOf(t *testing.T) {
	cases := map[string]string{
		"https://Example.COM:8443/x": "example.com",
		"example.com:80":             "example.com",
		"example.com.":               "example.com",
		"[::1]:8080":                 "::1",
		"user@example.com/x":         "example.com",
		"":                           "",
	}
	for input, want := range cases {
		if got := HostOf(input); got != want {
			t.Fatalf("HostOf(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRulesAndDescribe(t *testing.T) {
	policy, err := New(Options{Allow: []string{"a.test"}, Deny: []string{"b.test"}})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	rules := policy.Rules()
	if len(rules) != 2 || rules[0].Action != ActionAllow || rules[1].Action != ActionDeny {
		t.Fatalf("rules = %+v", rules)
	}
	description := policy.Describe()
	for _, want := range []string{"default=allow", "a.test", "b.test"} {
		if !strings.Contains(description, want) {
			t.Fatalf("describe = %q", description)
		}
	}
}
