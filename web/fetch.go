package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// FetchOptions configures a Fetcher.
type FetchOptions struct {
	// Timeout bounds one fetch, redirects and body included.
	Timeout time.Duration
	// MaxBytes caps the response body that is read.
	MaxBytes int64
	// MaxRedirects caps the redirect chain.
	MaxRedirects int
	// AllowPrivate permits loopback, private and link-local targets.
	// It exists for local documentation servers and tests; production
	// runs leave it off.
	AllowPrivate bool
	// UserAgent identifies the harness to the site.
	UserAgent string
	// Allow, when set, decides whether a URL may be fetched at all. It is
	// consulted for the initial URL and for every redirect hop, so a policy
	// cannot be bypassed with a 302.
	Allow func(rawURL string) error
}

// Defaults for a Fetcher.
const (
	defaultFetchTimeout      = 30 * time.Second
	defaultFetchMaxBytes     = 2 << 20
	defaultFetchMaxRedirects = 5
	defaultUserAgent         = "auto-harness/1.0 (+https://github.com/NanQiaoMi/auto-harness)"
	fetchCacheTTL            = 5 * time.Minute
	fetchCacheMax            = 64
)

// Page is one fetched document after conversion to text.
type Page struct {
	// URL is the final URL after redirects.
	URL string
	// Status is the HTTP status, always 2xx for a returned page.
	Status int
	// ContentType is the response media type without parameters.
	ContentType string
	// Title is the HTML <title>, when the page had one.
	Title string
	// Text is the readable body: extracted text for HTML, the decoded
	// body for JSON, XML and plain text.
	Text string
	// Bytes is how many body bytes were read.
	Bytes int
	// Truncated reports that the body hit MaxBytes.
	Truncated bool
}

// Fetcher downloads pages and keeps a short-lived per-run cache.
//
// The transport checks every address it connects to: a URL whose host
// resolves to loopback, a private range or a link-local address is
// refused, which keeps a fetched page away from the harness's own
// network, cloud metadata endpoints and localhost services. Redirects
// are dialed through the same check.
type Fetcher struct {
	opts   FetchOptions
	client *http.Client

	mu    sync.Mutex
	cache map[string]cachedPage
}

type cachedPage struct {
	page Page
	at   time.Time
}

// NewFetcher creates a fetcher. Zero options use the safe defaults.
func NewFetcher(opts FetchOptions) *Fetcher {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultFetchTimeout
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = defaultFetchMaxBytes
	}
	if opts.MaxRedirects <= 0 {
		opts.MaxRedirects = defaultFetchMaxRedirects
	}
	if strings.TrimSpace(opts.UserAgent) == "" {
		opts.UserAgent = defaultUserAgent
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyFromEnvironment
	transport.DialContext = safeDialContext(opts, proxyAddressSet())
	f := &Fetcher{opts: opts, cache: map[string]cachedPage{}}
	f.client = &http.Client{
		Transport: transport,
		Timeout:   opts.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= opts.MaxRedirects {
				return fmt.Errorf("web: stopped after %d redirects", opts.MaxRedirects)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("web: redirect to unsupported scheme %q", req.URL.Scheme)
			}
			if f.opts.Allow != nil {
				if err := f.opts.Allow(req.URL.String()); err != nil {
					return fmt.Errorf("web: redirect: %w", err)
				}
			}
			return nil
		},
	}
	return f
}

// Fetch downloads one URL and returns its readable form. Successful
// pages are cached for a few minutes, so a model that reads a page
// twice does not hit the site twice.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Page, error) {
	target, err := validateURL(rawURL)
	if err != nil {
		return Page{}, err
	}
	if f.opts.Allow != nil {
		if err := f.opts.Allow(target.String()); err != nil {
			return Page{}, fmt.Errorf("web: %w", err)
		}
	}
	key := target.String()
	if page, ok := f.cached(key); ok {
		return page, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, key, nil)
	if err != nil {
		return Page{}, fmt.Errorf("web: %w", err)
	}
	req.Header.Set("User-Agent", f.opts.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,text/plain;q=0.8,*/*;q=0.1")

	resp, err := f.client.Do(req)
	if err != nil {
		return Page{}, fmt.Errorf("web: fetch %s: %w", key, err)
	}
	defer resp.Body.Close()
	finalURL := key
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Page{}, fmt.Errorf("web: %s returned HTTP %d", finalURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, f.opts.MaxBytes+1))
	if err != nil {
		return Page{}, fmt.Errorf("web: read %s: %w", finalURL, err)
	}
	truncated := int64(len(body)) > f.opts.MaxBytes
	if truncated {
		body = body[:f.opts.MaxBytes]
	}

	mediaType := mediaTypeOf(resp.Header.Get("Content-Type"))
	page := Page{
		URL:         finalURL,
		Status:      resp.StatusCode,
		ContentType: mediaType,
		Bytes:       len(body),
		Truncated:   truncated,
	}
	if mediaType == "" {
		mediaType = sniffMediaType(body)
		page.ContentType = mediaType
	}
	switch {
	case isHTML(mediaType):
		doc := HTMLToText(body)
		page.Title = doc.Title
		page.Text = doc.Text
	case isTextual(mediaType):
		page.Text = strings.TrimSpace(toValidUTF8(body))
		if isJSON(mediaType) {
			if pretty, ok := prettifyJSON(body); ok {
				page.Text = pretty
			}
		}
	default:
		return Page{}, fmt.Errorf("web: %s returned unsupported content type %q", finalURL, mediaType)
	}
	f.store(key, page)
	return page, nil
}

func (f *Fetcher) cached(key string) (Page, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.cache[key]
	if !ok || time.Since(entry.at) > fetchCacheTTL {
		if ok {
			delete(f.cache, key)
		}
		return Page{}, false
	}
	return entry.page, true
}

func (f *Fetcher) store(key string, page Page) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cache) >= fetchCacheMax {
		// Drop the oldest entry; the cache is small and only serves a
		// run's repeated reads.
		var oldestKey string
		var oldest time.Time
		for k, entry := range f.cache {
			if oldestKey == "" || entry.at.Before(oldest) {
				oldestKey, oldest = k, entry.at
			}
		}
		if oldestKey != "" {
			delete(f.cache, oldestKey)
		}
	}
	f.cache[key] = cachedPage{page: page, at: time.Now()}
}

// validateURL accepts only http(s) URLs with a host and no embedded
// credentials.
func validateURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("web: url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("web: invalid url %q: %w", raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("web: unsupported url scheme %q (use http or https)", parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("web: url %q has no host", raw)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("web: url %q must not embed credentials", raw)
	}
	parsed.Fragment = ""
	return parsed, nil
}

func mediaTypeOf(header string) string {
	mediaType := strings.TrimSpace(strings.Split(header, ";")[0])
	return strings.ToLower(mediaType)
}

func isHTML(mediaType string) bool {
	return mediaType == "text/html" || mediaType == "application/xhtml+xml"
}

func isJSON(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func isTextual(mediaType string) bool {
	return strings.HasPrefix(mediaType, "text/") || isJSON(mediaType) ||
		mediaType == "application/xml" || strings.HasSuffix(mediaType, "+xml")
}

// sniffMediaType guesses from the first bytes when the server sends no
// Content-Type. HTML is the common case worth handling; anything else
// is treated as plain text so a README served without a type is still
// readable.
func sniffMediaType(body []byte) string {
	if len(body) > 512 {
		body = body[:512]
	}
	head := strings.ToLower(strings.TrimSpace(string(body)))
	switch {
	case strings.HasPrefix(head, "<!doctype html"), strings.HasPrefix(head, "<html"):
		return "text/html"
	case strings.HasPrefix(head, "<"):
		// XML, Atom and similar markup are returned as text.
		return "application/xml"
	default:
		return "text/plain"
	}
}

func prettifyJSON(body []byte) (string, bool) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, body, "", "  "); err != nil {
		return "", false
	}
	return strings.TrimSpace(buf.String()), true
}

func toValidUTF8(body []byte) string {
	return strings.ToValidUTF8(string(body), string(utf8.RuneError))
}

// safeDialContext resolves the target and refuses private addresses
// before connecting. Connecting to the checked IP, rather than letting
// the resolver answer again, also closes the DNS-rebinding window.
func safeDialContext(opts FetchOptions, proxyAddrs map[string]bool) func(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("web: %w", err)
		}
		// A proxy is operator-configured through the environment; its
		// own address is internal by design and is not a target the
		// model chose. The match is host:port so the exemption cannot
		// widen into "every port on the proxy's host".
		if opts.AllowPrivate || proxyAddrs[strings.ToLower(net.JoinHostPort(host, port))] {
			return dialer.DialContext(ctx, network, address)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("web: resolve %s: %w", host, err)
		}
		var refused []string
		var lastErr error
		for _, ip := range ips {
			addr, ok := netip.AddrFromSlice(ip.IP)
			if !ok {
				continue
			}
			if blockedAddress(addr) {
				refused = append(refused, ip.IP.String())
				continue
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, lastErr
		}
		if len(refused) > 0 {
			return nil, fmt.Errorf("web: refusing to connect to %s: private or loopback address (%s)",
				host, strings.Join(refused, ", "))
		}
		return nil, fmt.Errorf("web: %s resolved to no usable address", host)
	}
}

// blockedPrefixes covers ranges that Go's IP predicates do not treat as
// private but that are still internal to a machine or a cloud network.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved
	netip.MustParsePrefix("fc00::/7"),      // unique local
	netip.MustParsePrefix("fe80::/10"),     // link local
	netip.MustParsePrefix("ff00::/8"),      // multicast
}

// blockedAddress reports whether an address belongs to the machine, a
// private network or a non-routable range.
func blockedAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// proxyAddressSet collects the host:port of the proxy variables the
// transport honours, so a proxy on a private network is not mistaken for a
// private target.
//
// The exemption is keyed by the proxy's full address, not its host: a
// proxy listening on 127.0.0.1:3128 must not make every loopback port
// reachable, or the guard would exempt the harness's own services from
// SSRF checks whenever a developer runs a local proxy.
func proxyAddressSet() map[string]bool {
	out := map[string]bool{}
	for _, name := range []string{
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "all_proxy",
	} {
		raw := strings.TrimSpace(os.Getenv(name))
		if raw == "" {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Hostname() == "" {
			continue
		}
		port := parsed.Port()
		if port == "" {
			if strings.EqualFold(parsed.Scheme, "https") {
				port = "443"
			} else {
				port = "80"
			}
		}
		out[strings.ToLower(net.JoinHostPort(parsed.Hostname(), port))] = true
	}
	return out
}
