package egress

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Proxy is a loopback HTTP proxy that answers with a policy.
//
// A subprocess cannot be handed a callback, only an address: HTTP_PROXY
// and its relatives are the interception point every platform offers to
// a child process. The proxy terminates the child's request, asks the
// same policy the harness asks for its own tools, and only then opens the
// upstream connection — so a refused destination is refused before a
// socket exists.
//
// Coverage is honest but partial: a child that ignores the proxy
// variables, or speaks a protocol that has no proxy convention, is not
// seen here. The operating-system sandbox is the backstop that can deny
// every socket such a child opens; CurrentConfinement says which of the
// two a platform can offer.
type Proxy struct {
	// policy is the rule set every proxied connection is checked
	// against.
	policy *Policy
	// dial opens an upstream connection. A test substitutes a counting
	// dialer to prove that a refusal happens before the socket.
	dial func(ctx context.Context, network, address string) (net.Conn, error)

	mu       sync.Mutex
	listener net.Listener
	server   *http.Server
	forward  *http.Transport
}

// NewProxy creates a proxy for a policy. Start listens on loopback.
func NewProxy(policy *Policy) *Proxy {
	return &Proxy{policy: policy, dial: defaultDial}
}

// defaultDial is the outbound dialer; it is a variable so a test can
// replace it without a server.
func defaultDial(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	return dialer.DialContext(ctx, network, address)
}

// Start listens on an ephemeral loopback port and serves the proxy.
//
// It only starts for an enabled policy: a proxy that enforces nothing
// would break a child's traffic while implying a constraint that is not
// there.
func (p *Proxy) Start() error {
	if p == nil {
		return fmt.Errorf("egress: no proxy to start")
	}
	if p.policy == nil || !p.policy.Enabled() {
		return fmt.Errorf("egress: a policy proxy needs an enabled policy")
	}
	p.mu.Lock()
	if p.listener != nil {
		p.mu.Unlock()
		return fmt.Errorf("egress: proxy already started")
	}
	dial := p.dial
	if dial == nil {
		dial = defaultDial
	}
	guard := p.policy.DialControl()
	// The forward transport carries plain-HTTP proxy requests. Its dial
	// is guarded too: the request was already checked, but the socket is
	// the last place where a policy can hold.
	p.forward = &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if err := guard(network, address); err != nil {
				return nil, err
			}
			return dial(ctx, network, address)
		},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		p.forward = nil
		p.mu.Unlock()
		return fmt.Errorf("egress: proxy listener: %w", err)
	}
	server := &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	p.listener = listener
	p.server = server
	p.mu.Unlock()

	go func() { _ = server.Serve(listener) }()
	return nil
}

// Addr returns the proxy's loopback address, or "" when it is not
// listening.
func (p *Proxy) Addr() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listener == nil {
		return ""
	}
	return p.listener.Addr().String()
}

// URL is the proxy as an HTTP URL, or "" when it is not listening.
func (p *Proxy) URL() string {
	addr := p.Addr()
	if addr == "" {
		return ""
	}
	return "http://" + addr
}

// Env returns the environment variables that point a child at the proxy.
//
// It returns nil until the proxy is listening: an environment that names
// nothing would break the child instead of constraining it. Both
// spellings are set because runtimes disagree about which one they read,
// and NO_PROXY is cleared — an inherited NO_PROXY (a "*" on many
// developer machines) is precisely a way around the policy.
func (p *Proxy) Env() map[string]string {
	url := p.URL()
	if url == "" {
		return nil
	}
	return map[string]string{
		"HTTP_PROXY":  url,
		"HTTPS_PROXY": url,
		"ALL_PROXY":   url,
		"http_proxy":  url,
		"https_proxy": url,
		"all_proxy":   url,
		"NO_PROXY":    "",
		"no_proxy":    "",
	}
}

// Close stops the proxy.
func (p *Proxy) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	server, forward, listener := p.server, p.forward, p.listener
	p.server, p.forward, p.listener = nil, nil, nil
	p.mu.Unlock()

	if forward != nil {
		forward.CloseIdleConnections()
	}
	if listener != nil {
		_ = listener.Close()
	}
	if server != nil {
		_ = server.Close()
	}
	return nil
}

// ServeHTTP routes one proxy request: a CONNECT tunnel, or a plain HTTP
// request in absolute form.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if r.URL == nil || r.URL.Host == "" {
		// Not a proxy request. Refusing is the fail-closed answer: the
		// proxy has no destination to check.
		http.Error(w, "egress: proxy request without a target host", http.StatusBadRequest)
		return
	}
	p.forwardRequest(w, r)
}

// tunnel serves a CONNECT request: check the authority, then lift the
// connection to a byte pipe.
func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	target := authority(r.Host, "443")
	if err := p.policy.CheckHostPort(target); err != nil {
		p.refuse(w, err)
		return
	}
	dial := p.dial
	if dial == nil {
		dial = defaultDial
	}
	upstream, err := dial(r.Context(), "tcp", target)
	if err != nil {
		http.Error(w, "egress: upstream "+target+": "+err.Error(), http.StatusBadGateway)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "egress: this connection cannot tunnel", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	_, _ = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
	_ = buffered.Flush()
	pipe(client, upstream)
}

// forwardRequest serves a plain HTTP proxy request.
func (p *Proxy) forwardRequest(w http.ResponseWriter, r *http.Request) {
	if err := p.policy.CheckHostPort(r.URL.Host); err != nil {
		p.refuse(w, err)
		return
	}
	p.mu.Lock()
	forward := p.forward
	p.mu.Unlock()
	if forward == nil {
		http.Error(w, "egress: the proxy is not started", http.StatusBadGateway)
		return
	}

	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Header = r.Header.Clone()
	if out.URL.Scheme == "" {
		out.URL.Scheme = "http"
	}
	removeHopByHop(out.Header)
	resp, err := forward.RoundTrip(out)
	if err != nil {
		http.Error(w, "egress: upstream "+r.URL.Host+": "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	removeHopByHop(w.Header())
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// refuse answers with the policy error, so the child sees the domain and
// the rule that refused it rather than an opaque failure.
func (p *Proxy) refuse(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, err.Error()+"\n")
}

// authority completes a CONNECT target with its default port.
func authority(target, defaultPort string) string {
	if target == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(target); err == nil {
		return target
	}
	if strings.HasPrefix(target, "[") && strings.HasSuffix(target, "]") {
		return target + ":" + defaultPort
	}
	return net.JoinHostPort(target, defaultPort)
}

// pipe shuttles bytes both ways and closes both sides when either ends,
// so a tunnel has one lifetime instead of two goroutines that can outlive
// the request.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

// removeHopByHop drops the headers that belong to one connection.
func removeHopByHop(header http.Header) {
	for _, name := range strings.Split(header.Get("Connection"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			header.Del(name)
		}
	}
	for _, name := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive",
		"Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer",
		"Transfer-Encoding", "Upgrade",
	} {
		header.Del(name)
	}
}
