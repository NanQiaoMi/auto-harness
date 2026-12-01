package runtime

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/mcp"
	"github.com/NanQiaoMi/auto-harness/plugins"
	"github.com/NanQiaoMi/auto-harness/tools"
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

// TestStartPluginEgress checks the lifecycle: no policy means no proxy and
// no environment, an enabled policy means a loopback proxy the child is
// pointed at.
func TestStartPluginEgress(t *testing.T) {
	if proxy, env, err := startPluginEgress(nil); proxy != nil || env != nil || err != nil {
		t.Fatalf("no policy: proxy %v env %v err %v", proxy, env, err)
	}
	empty, err := egress.New(egress.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if proxy, env, err := startPluginEgress(empty); proxy != nil || env != nil || err != nil {
		t.Fatalf("an empty policy means unrestricted: proxy %v env %v err %v", proxy, env, err)
	}

	policy, err := egress.New(egress.Options{
		Allow:   []string{"example.com"},
		Default: egress.ActionDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	proxy, env, err := startPluginEgress(policy)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer proxy.Close()
	if env["HTTP_PROXY"] != proxy.URL() || env["HTTPS_PROXY"] != proxy.URL() {
		t.Fatalf("env = %v, want %s", env, proxy.URL())
	}
	if !strings.HasPrefix(proxy.URL(), "http://127.0.0.1:") {
		t.Fatalf("proxy URL = %q, want loopback", proxy.URL())
	}
}

// TestPluginLoaderInjectsEgressEnv checks both ways a plugin process is
// created: a discovered plugin and the hand-configured extension_command.
// The manifest's own HTTP_PROXY must lose — otherwise a plugin could route
// around the policy.
func TestPluginLoaderInjectsEgressEnv(t *testing.T) {
	isolateHome(t)
	root := t.TempDir()
	dir := filepath.Join(root, "proxied")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
	  "schema_version": 1,
	  "name": "proxied",
	  "version": "1.0.0",
	  "command": ["python3", "plugin.py"],
	  "env": {"HTTP_PROXY": "http://manifest.invalid:3128", "PLUGIN_VALUE": "kept"}
	}`
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.py"), []byte("#!/usr/bin/env python3\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	const proxyURL = "http://127.0.0.1:41000"
	loader := &extensionLoader{
		projectRoot: t.TempDir(),
		cfg:         &config.Config{ExtensionDirs: []string{root}, ExtensionCommand: "python3 ext.py"},
		egressEnv: map[string]string{
			"HTTP_PROXY":  proxyURL,
			"HTTPS_PROXY": proxyURL,
			"NO_PROXY":    "",
		},
	}
	var sawPlugin, sawCommand bool
	for _, extension := range loader.build() {
		pe, ok := extension.(*ext.ProcessExtension)
		if !ok {
			continue
		}
		env := envMap(pe.Env)
		if env["HTTP_PROXY"] != proxyURL {
			t.Fatalf("%s HTTP_PROXY = %q, want %q", pe.Name(), env["HTTP_PROXY"], proxyURL)
		}
		if env["HTTPS_PROXY"] != proxyURL {
			t.Fatalf("%s HTTPS_PROXY = %q, want %q", pe.Name(), env["HTTPS_PROXY"], proxyURL)
		}
		if value, ok := env["NO_PROXY"]; !ok || value != "" {
			t.Fatalf("%s NO_PROXY = %q (present %v), want an empty override", pe.Name(), value, ok)
		}
		if got := envCount(pe.Env, "HTTP_PROXY"); got != 1 {
			t.Fatalf("%s has %d HTTP_PROXY entries: %v", pe.Name(), got, pe.Env)
		}
		if len(pe.Args) == 1 && pe.Args[0] == "ext.py" {
			sawCommand = true
			continue
		}
		sawPlugin = true
		if env["PLUGIN_VALUE"] != "kept" {
			t.Fatalf("the manifest's own environment was lost: %v", pe.Env)
		}
	}
	if !sawPlugin || !sawCommand {
		t.Fatalf("plugin=%v command=%v, want both paths covered", sawPlugin, sawCommand)
	}
}

// TestLoadMCPServersAppliesEgressPolicy checks the runtime wiring: the
// policy reaches the server connections, and a refused server fails with
// the policy error while an unrestricted run keeps its historical error.
func TestLoadMCPServersAppliesEgressPolicy(t *testing.T) {
	isolateHome(t)
	policy, err := egress.New(egress.Options{
		Allow:   []string{"allowed.test"},
		Default: egress.ActionDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{MCPServers: map[string]mcp.ServerConfig{
		"remote": {Name: "remote", URL: "http://denied.test/mcp", Timeout: 5},
	}}
	setup := loadMCPServers(t.Context(), cfg, t.TempDir(), tools.NewRegistry(), false, nil, nil, policy)
	defer setup.manager.Close()
	failure, ok := setup.errors["remote"]
	if !ok {
		t.Fatal("the refused server should have failed to connect")
	}
	for _, want := range []string{"denied.test", "allowlist"} {
		if !strings.Contains(failure.Error(), want) {
			t.Fatalf("error = %q, want %q in it", failure, want)
		}
	}

	// Without a policy the connection is attempted as before: the error
	// is a connection failure, not a policy refusal.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := listener.Addr().String()
	_ = listener.Close()
	free := &config.Config{MCPServers: map[string]mcp.ServerConfig{
		"local": {Name: "local", URL: "http://" + closedAddr + "/mcp", Timeout: 2},
	}}
	unrestricted := loadMCPServers(t.Context(), free, t.TempDir(), tools.NewRegistry(), false, nil, nil, nil)
	defer unrestricted.manager.Close()
	if err, ok := unrestricted.errors["local"]; ok && strings.Contains(err.Error(), "egress") {
		t.Fatalf("an unrestricted run produced a policy error: %v", err)
	}
}

// envMap reads a "KEY=VALUE" list into a map.
func envMap(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if key, value, found := strings.Cut(entry, "="); found {
			out[key] = value
		}
	}
	return out
}

// envCount counts the entries for one key.
func envCount(entries []string, key string) int {
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry, key+"=") {
			count++
		}
	}
	return count
}
