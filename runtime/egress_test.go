package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/web"
)

func TestLoadEgress(t *testing.T) {
	if policy, err := loadEgress(&config.Config{}); err != nil || policy != nil {
		t.Fatalf("an empty config must mean unrestricted: %+v %v", policy, err)
	}
	policy, err := loadEgress(&config.Config{Egress: &config.EgressConfig{
		Allow:   []string{"example.com"},
		Default: "deny",
	}})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !policy.Enabled() || !policy.Allow("example.com") || policy.Allow("evil.test") {
		t.Fatalf("policy = %s", policy.Describe())
	}
	if _, err := loadEgress(&config.Config{Egress: &config.EgressConfig{Allow: []string{"https://bad"}}}); err == nil {
		t.Fatal("a malformed rule must fail the run")
	}
}

func TestAllowFetchHook(t *testing.T) {
	if hook := allowFetch(nil); hook != nil {
		t.Fatal("a nil policy must produce no hook")
	}
	policy, err := egress.New(egress.Options{Allow: []string{"example.com"}, Default: egress.ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	hook := allowFetch(policy)
	if hook == nil {
		t.Fatal("a policy must produce a hook")
	}
	if err := hook("https://example.com/x"); err != nil {
		t.Fatalf("allowed host: %v", err)
	}
	if err := hook("https://evil.test/x"); err == nil {
		t.Fatal("a denied host must fail")
	}
}

// TestEgressBlocksFetches checks the wiring end to end: a policy refusal
// happens before any request leaves the process.
func TestEgressBlocksFetches(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("<html><body>hello</body></html>"))
	}))
	defer server.Close()

	policy, err := egress.New(egress.Options{Allow: []string{"allowed.test"}, Default: egress.ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	fetcher := web.NewFetcher(web.FetchOptions{AllowPrivate: true, Allow: allowFetch(policy)})
	if _, err := fetcher.Fetch(context.Background(), server.URL); err == nil {
		t.Fatal("the fetch should have been refused by the policy")
	} else if !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("err = %v", err)
	}
	if hits != 0 {
		t.Fatalf("the server was reached %d times", hits)
	}
}
