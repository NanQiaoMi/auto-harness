package mcp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// mcpDialCounter records every address the transport tried to dial, so a
// test can prove a refused server never reached a socket.
type mcpDialCounter struct {
	mu    sync.Mutex
	calls []string
	base  func(ctx context.Context, network, address string) (net.Conn, error)
}

func newMCPDialCounter() *mcpDialCounter {
	return &mcpDialCounter{base: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}
}

func (d *mcpDialCounter) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls = append(d.calls, address)
	d.mu.Unlock()
	return d.base(ctx, network, address)
}

func (d *mcpDialCounter) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func (d *mcpDialCounter) addresses() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.calls...)
}

// testServerHost returns the host of an httptest server, which is what an
// egress pattern names.
func testServerHost(t *testing.T, server *httptest.Server) string {
	t.Helper()
	host, _, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split %q: %v", server.Listener.Addr(), err)
	}
	return host
}

// TestHTTPTransportRefusesDeniedHostBeforeDial is the zero-hit proof for
// the MCP HTTP client: the policy refuses the URL and the dialer is never
// called.
func TestHTTPTransportRefusesDeniedHostBeforeDial(t *testing.T) {
	policy, err := egress.New(egress.Options{Allow: []string{"allowed.test"}, Default: egress.ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	dialer := newMCPDialCounter()
	transport := NewHTTPTransportWithOptions("http://denied.test:8080/mcp", HTTPTransportOptions{
		Policy:      policy,
		DialContext: dialer.DialContext,
	})
	err = transport.Call(context.Background(), MethodInitialize, nil, nil)
	if err == nil {
		t.Fatal("a denied server must fail")
	}
	for _, want := range []string{"denied.test", "allowlist"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q in it", err, want)
		}
	}
	if got := dialer.count(); got != 0 {
		t.Fatalf("the refused server reached the dialer %d time(s): %v", got, dialer.addresses())
	}
}

// TestHTTPTransportRefusalNamesTheRule checks the message a user reads:
// the domain and the deny pattern that refused it.
func TestHTTPTransportRefusalNamesTheRule(t *testing.T) {
	policy, err := egress.New(egress.Options{Deny: []string{"*.blocked.test"}})
	if err != nil {
		t.Fatal(err)
	}
	dialer := newMCPDialCounter()
	transport := NewHTTPTransportWithOptions("https://api.blocked.test/mcp", HTTPTransportOptions{
		Policy:      policy,
		DialContext: dialer.DialContext,
	})
	err = transport.Call(context.Background(), MethodInitialize, nil, nil)
	if err == nil {
		t.Fatal("a denied server must fail")
	}
	for _, want := range []string{"api.blocked.test", "*.blocked.test"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q in it", err, want)
		}
	}
	if got := dialer.count(); got != 0 {
		t.Fatalf("the refused server reached the dialer %d time(s)", got)
	}
}

// TestHTTPTransportAllowsPermittedHost proves the positive path still
// dials and speaks the protocol.
func TestHTTPTransportAllowsPermittedHost(t *testing.T) {
	server := newTestHTTPServer(t)
	policy, err := egress.New(egress.Options{
		Allow:   []string{testServerHost(t, server)},
		Default: egress.ActionDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	dialer := newMCPDialCounter()
	transport := NewHTTPTransportWithOptions(server.URL+"/mcp", HTTPTransportOptions{
		Policy:      policy,
		DialContext: dialer.DialContext,
	})
	var result InitializeResult
	if err := transport.Call(context.Background(), MethodInitialize,
		InitializeParams{ProtocolVersion: ProtocolVersion}, &result); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if result.ServerInfo.Name != "http-server" {
		t.Fatalf("server info = %+v", result.ServerInfo)
	}
	if got := dialer.count(); got == 0 {
		t.Fatal("an allowed server must actually be dialed")
	}
}

// TestHTTPTransportChecksRedirects keeps a permitted server from handing
// the client a refused destination: the hop is checked before it dials.
func TestHTTPTransportChecksRedirects(t *testing.T) {
	origin := httptest.NewServer(http.RedirectHandler("http://denied.test/mcp", http.StatusFound))
	defer origin.Close()

	policy, err := egress.New(egress.Options{
		Allow:   []string{testServerHost(t, origin)},
		Default: egress.ActionDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	dialer := newMCPDialCounter()
	transport := NewHTTPTransportWithOptions(origin.URL, HTTPTransportOptions{
		Policy:      policy,
		DialContext: dialer.DialContext,
	})
	err = transport.Call(context.Background(), MethodInitialize, nil, nil)
	if err == nil {
		t.Fatal("a redirect to a denied host must fail")
	}
	for _, want := range []string{"denied.test", "allowlist"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q in it", err, want)
		}
	}
	for _, address := range dialer.addresses() {
		if strings.Contains(address, "denied.test") {
			t.Fatalf("the redirect target was dialed: %v", dialer.addresses())
		}
	}
}

// TestConnectRefusesDeniedURL checks the early refusal: a refused server
// fails at connect, before a transport exists.
func TestConnectRefusesDeniedURL(t *testing.T) {
	policy, err := egress.New(egress.Options{Allow: []string{"allowed.test"}, Default: egress.ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ConnectWithOptions(context.Background(),
		ServerConfig{Name: "remote", URL: "http://denied.test/mcp"},
		ConnectOptions{Egress: policy})
	if err == nil {
		t.Fatal("a denied server must not connect")
	}
	for _, want := range []string{"remote", "denied.test"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q in it", err, want)
		}
	}
}

// TestConnectWithOptionsAllowsPermittedHost checks the wiring from a
// server configuration down to a working client.
func TestConnectWithOptionsAllowsPermittedHost(t *testing.T) {
	server := newTestHTTPServer(t)
	policy, err := egress.New(egress.Options{
		Allow:   []string{testServerHost(t, server)},
		Default: egress.ActionDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	client, err := ConnectWithOptions(context.Background(),
		ServerConfig{Name: "http", URL: server.URL, Timeout: 10},
		ConnectOptions{Egress: policy})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()
	if names := client.Tools(); len(names) != 1 || names[0].Name != "echo" {
		t.Fatalf("tools = %+v", names)
	}
}

// TestHTTPTransportWithoutPolicyIsUnrestricted pins the historical
// behavior: no policy means the client is left exactly as it was.
func TestHTTPTransportWithoutPolicyIsUnrestricted(t *testing.T) {
	server := newTestHTTPServer(t)
	transport := NewHTTPTransport(server.URL, nil)
	if transport.client.Transport != nil {
		t.Fatalf("transport = %#v, want the default client", transport.client.Transport)
	}
	if transport.client.CheckRedirect != nil {
		t.Fatal("a redirect hook must not be installed without a policy")
	}
	var result InitializeResult
	if err := transport.Call(context.Background(), MethodInitialize, nil, &result); err != nil {
		t.Fatalf("initialize: %v", err)
	}
}

// TestManagerAppliesEgressPolicy pins the runtime wiring point: the
// policy installed on the manager reaches the connections it opens.
func TestManagerAppliesEgressPolicy(t *testing.T) {
	policy, err := egress.New(egress.Options{Allow: []string{"allowed.test"}, Default: egress.ActionDeny})
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(tools.NewRegistry())
	manager.SetEgressPolicy(policy)
	err = manager.Connect(context.Background(), ServerConfig{Name: "remote", URL: "http://denied.test/mcp"})
	if err == nil {
		t.Fatal("a denied server must not connect through the manager")
	}
	if !strings.Contains(err.Error(), "denied.test") {
		t.Fatalf("error = %q", err)
	}
	if _, ok := manager.Client("remote"); ok {
		t.Fatal("a refused server must not be registered")
	}
}
