package egress

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// countingDialer records every address a dial was attempted for, so a
// test can assert that a refused destination never reached a socket.
type countingDialer struct {
	mu    sync.Mutex
	calls []string
	base  func(ctx context.Context, network, address string) (net.Conn, error)
}

func newCountingDialer() *countingDialer {
	return &countingDialer{base: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}
}

func (d *countingDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls = append(d.calls, address)
	d.mu.Unlock()
	return d.base(ctx, network, address)
}

func (d *countingDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func (d *countingDialer) addresses() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.calls...)
}

// startTestProxy starts a proxy with a counting dialer.
func startTestProxy(t *testing.T, policy *Policy) (*Proxy, *countingDialer) {
	t.Helper()
	proxy := NewProxy(policy)
	dialer := newCountingDialer()
	proxy.dial = dialer.DialContext
	if err := proxy.Start(); err != nil {
		t.Fatalf("start proxy: %v", err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	return proxy, dialer
}

func TestCheckHostPortNamesTheRule(t *testing.T) {
	policy, err := New(Options{Deny: []string{"*.blocked.test"}})
	if err != nil {
		t.Fatal(err)
	}
	refusal := policy.CheckHostPort("api.blocked.test:8443")
	if refusal == nil {
		t.Fatal("a denied host must be refused")
	}
	for _, want := range []string{"api.blocked.test", "*.blocked.test"} {
		if !strings.Contains(refusal.Error(), want) {
			t.Fatalf("error = %q, want %q in it", refusal.Error(), want)
		}
	}
	if err := policy.CheckHostPort("docs.test:443"); err != nil {
		t.Fatalf("an unmatched host passes the default: %v", err)
	}
	if err := policy.CheckHostPort(""); err == nil {
		t.Fatal("a target without a host cannot be allowed")
	}
}

func TestDialControl(t *testing.T) {
	if guard := (*Policy)(nil).DialControl(); guard != nil {
		t.Fatal("a nil policy must not produce a guard")
	}
	if guard := (&Policy{}).DialControl(); guard != nil {
		t.Fatal("an empty policy must not produce a guard")
	}
	policy, err := New(Options{Allow: []string{"allowed.test"}, Default: ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	guard := policy.DialControl()
	if guard == nil {
		t.Fatal("an enabled policy must produce a guard")
	}
	if err := guard("tcp", "allowed.test:443"); err != nil {
		t.Fatalf("allowed: %v", err)
	}
	if err := guard("tcp", "other.test:443"); err == nil {
		t.Fatal("unlisted: must be refused")
	}
	if !strings.Contains(guard("tcp", "other.test:443").Error(), "allowlist") {
		t.Fatalf("error = %v", guard("tcp", "other.test:443"))
	}
}

// TestProxyRefusesDeniedHostBeforeDial is the zero-hit proof: the CONNECT
// authority is refused by the policy and the upstream dialer is never
// called.
func TestProxyRefusesDeniedHostBeforeDial(t *testing.T) {
	policy, err := New(Options{Allow: []string{"allowed.test"}, Default: ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	proxy, dialer := startTestProxy(t, policy)

	conn, err := net.Dial("tcp", proxy.Addr())
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "CONNECT denied.test:443 HTTP/1.1\r\nHost: denied.test:443\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, body = %q", resp.StatusCode, body)
	}
	for _, want := range []string{"denied.test", "allowlist"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("body = %q, want %q in it", body, want)
		}
	}
	if got := dialer.count(); got != 0 {
		t.Fatalf("the refused host reached the dialer %d time(s): %v", got, dialer.addresses())
	}
}

// TestProxyRefusalNamesTheMatchedRule checks the error a child sees: the
// domain and the deny pattern that refused it.
func TestProxyRefusalNamesTheMatchedRule(t *testing.T) {
	policy, err := New(Options{Deny: []string{"*.blocked.test"}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, dialer := startTestProxy(t, policy)

	response, err := (&http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(mustURL(t, proxy.URL()))},
	}).Get("http://api.blocked.test/resource")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, body = %q", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "*.blocked.test") {
		t.Fatalf("body = %q, want the deny rule", body)
	}
	if got := dialer.count(); got != 0 {
		t.Fatalf("the refused host reached the dialer %d time(s)", got)
	}
}

// TestProxyTunnelsAllowedHost proves the positive path through CONNECT.
func TestProxyTunnelsAllowedHost(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tunneled")
	}))
	defer upstream.Close()
	upstreamAddr := upstream.Listener.Addr().String()

	policy, err := New(Options{Allow: []string{"127.0.0.1"}, Default: ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	proxy, dialer := startTestProxy(t, policy)

	conn, err := net.Dial("tcp", proxy.Addr())
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", upstreamAddr, upstreamAddr)
	reader := bufio.NewReader(conn)
	connect, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read connect: %v", err)
	}
	if connect.StatusCode != http.StatusOK {
		t.Fatalf("connect status = %d", connect.StatusCode)
	}
	_, _ = fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", upstreamAddr)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if string(body) != "tunneled" {
		t.Fatalf("body = %q", body)
	}
	if got := dialer.count(); got != 1 {
		t.Fatalf("dialer calls = %d, want 1 (%v)", got, dialer.addresses())
	}
}

// TestProxyForwardsPlainHTTP covers the absolute-form branch, which is
// what a proxy-aware client uses for http:// URLs.
func TestProxyForwardsPlainHTTP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "forwarded")
	}))
	defer upstream.Close()

	policy, err := New(Options{Allow: []string{"127.0.0.1"}, Default: ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	proxy, dialer := startTestProxy(t, policy)

	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mustURL(t, proxy.URL()))}}
	response, err := client.Get(upstream.URL + "/thing")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if string(body) != "forwarded" {
		t.Fatalf("body = %q", body)
	}
	if got := dialer.count(); got != 1 {
		t.Fatalf("dialer calls = %d, want 1 (%v)", got, dialer.addresses())
	}
}

// TestProxyRefusesRequestWithoutTarget keeps the fail-closed answer for a
// request that is not a proxy request: no destination means no decision,
// and no decision means no connection.
func TestProxyRefusesRequestWithoutTarget(t *testing.T) {
	policy, err := New(Options{Allow: []string{"allowed.test"}, Default: ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	proxy, dialer := startTestProxy(t, policy)

	conn, err := net.Dial("tcp", proxy.Addr())
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "GET /local HTTP/1.1\r\nHost: nosuchhost.invalid\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	if got := dialer.count(); got != 0 {
		t.Fatalf("a request without a target reached the dialer %d time(s)", got)
	}
}

func TestProxyEnv(t *testing.T) {
	policy, err := New(Options{Allow: []string{"allowed.test"}, Default: ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	proxy := NewProxy(policy)
	if env := proxy.Env(); env != nil {
		t.Fatalf("env before start = %v, want nil", env)
	}
	if err := proxy.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer proxy.Close()

	env := proxy.Env()
	if env == nil {
		t.Fatal("a started proxy must produce an environment")
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if env[key] != proxy.URL() {
			t.Fatalf("%s = %q, want %q", key, env[key], proxy.URL())
		}
	}
	// NO_PROXY must be present and empty: an inherited NO_PROXY is a way
	// around the policy.
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		value, ok := env[key]
		if !ok || value != "" {
			t.Fatalf("%s = %q (present %v), want an empty override", key, value, ok)
		}
	}
	if !strings.HasPrefix(proxy.URL(), "http://127.0.0.1:") {
		t.Fatalf("proxy URL = %q, want a loopback address", proxy.URL())
	}
}

func TestProxyNeedsAnEnabledPolicy(t *testing.T) {
	empty, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewProxy(empty).Start(); err == nil {
		t.Fatal("a proxy without a policy must not start")
	}
	if err := NewProxy(nil).Start(); err == nil {
		t.Fatal("a nil policy must not start a proxy")
	}
}

func TestConfinementNamesThePlatformMechanism(t *testing.T) {
	if got := CurrentConfinement().Platform; got != runtime.GOOS {
		t.Fatalf("platform = %q, want %q", got, runtime.GOOS)
	}
	cases := []struct {
		goos     string
		enforced bool
		want     string
	}{
		{"darwin", true, "seatbelt"},
		{"linux", true, "landlock+seccomp"},
		{"windows", false, "no OS network confinement"},
	}
	for _, c := range cases {
		confinement := confinementFor(c.goos)
		if confinement.Enforced() != c.enforced {
			t.Fatalf("%s: enforced = %v", c.goos, confinement.Enforced())
		}
		if !strings.Contains(confinement.Describe(), c.want) {
			t.Fatalf("%s describe = %q, want %q", c.goos, confinement.Describe(), c.want)
		}
		if !confinement.ProxyEnv {
			t.Fatalf("%s: the proxy environment is available on every platform", c.goos)
		}
	}
}

// mustURL parses a test URL or fails.
func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return parsed
}
