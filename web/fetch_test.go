package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testFetcher(t *testing.T, opts FetchOptions) *Fetcher {
	t.Helper()
	opts.AllowPrivate = true
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Second
	}
	return NewFetcher(opts)
}

func TestFetchHTMLPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); !strings.Contains(got, "auto-harness") {
			t.Errorf("user agent = %q", got)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Docs</title></head><body><h1>Title</h1><p>Body text.</p></body></html>`))
	}))
	defer server.Close()

	page, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), server.URL+"/guide")
	if err != nil {
		t.Fatal(err)
	}
	if page.Status != 200 || page.ContentType != "text/html" {
		t.Fatalf("page = %+v", page)
	}
	if page.Title != "Docs" || !strings.Contains(page.Text, "Body text.") {
		t.Fatalf("page = %+v", page)
	}
	if !strings.HasSuffix(page.URL, "/guide") {
		t.Fatalf("url = %s", page.URL)
	}
}

func TestFetchJSONIsPrettyPrinted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"b":1,"a":{"c":2}}`))
	}))
	defer server.Close()

	page, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.Text, "\n  \"b\": 1") {
		t.Fatalf("text = %q", page.Text)
	}
}

func TestFetchTruncatesBodyAtLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("0123456789ABCDEF"))
	}))
	defer server.Close()

	page, err := testFetcher(t, FetchOptions{MaxBytes: 10}).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !page.Truncated || page.Bytes != 10 || page.Text != "0123456789" {
		t.Fatalf("page = %+v", page)
	}
}

func TestFetchFollowsRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("redirected"))
	}))
	defer server.Close()

	page, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), server.URL+"/old")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(page.URL, "/new") || page.Text != "redirected" {
		t.Fatalf("page = %+v", page)
	}
}

func TestFetchStopsTheRedirectChain(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer server.Close()

	_, err := testFetcher(t, FetchOptions{MaxRedirects: 2}).Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("error = %v", err)
	}
}

func TestFetchReportsHTTPStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("error = %v", err)
	}
}

func TestFetchRefusesPrivateAndLoopback(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("secret"))
	}))
	defer server.Close()

	// A developer machine often runs a local proxy. It must only exempt
	// its own host:port, never the loopback target below.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:3128")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3128")
	t.Setenv("NO_PROXY", "")

	fetcher := NewFetcher(FetchOptions{Timeout: 2 * time.Second})
	for _, target := range []string{server.URL, strings.Replace(server.URL, "127.0.0.1", "localhost", 1)} {
		_, err := fetcher.Fetch(context.Background(), target)
		if err == nil || !strings.Contains(err.Error(), "private or loopback") {
			t.Fatalf("%s error = %v", target, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the server was reached %d times", hits.Load())
	}
}

func TestBlockedAddress(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "198.18.0.1", "::1", "fc00::1", "fe80::1", "ff02::1",
	}
	for _, text := range blocked {
		addr := netip.MustParseAddr(text)
		if !blockedAddress(addr) {
			t.Errorf("%s was not blocked", text)
		}
	}
	for _, text := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		addr := netip.MustParseAddr(text)
		if blockedAddress(addr) {
			t.Errorf("%s was blocked", text)
		}
	}
}

func TestFetchRejectsUnsafeURLs(t *testing.T) {
	cases := map[string]string{
		"":                                      "url is required",
		"ftp://example.com/file":                "unsupported url scheme",
		"file:///etc/passwd":                    "unsupported url scheme",
		"http://user:" + "pw" + "@example.com/": "credentials",
		"http:///no-host":                       "no host",
	}
	for target, want := range cases {
		_, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), target)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q error = %v, want %q", target, err, want)
		}
	}
}

func TestFetchTimesOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		_, _ = w.Write([]byte("late"))
	}))
	defer server.Close()

	start := time.Now()
	_, err := testFetcher(t, FetchOptions{Timeout: 100 * time.Millisecond}).Fetch(context.Background(), server.URL)
	if err == nil {
		t.Fatal("fetch returned no error")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestFetchCachesRepeatedURLs(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("cached"))
	}))
	defer server.Close()

	fetcher := testFetcher(t, FetchOptions{})
	for i := 0; i < 2; i++ {
		if _, err := fetcher.Fetch(context.Background(), server.URL); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1", hits.Load())
	}
}

func TestFetchSniffsMissingContentType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Content-Type"] = nil
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Sniffed</title></head><body>text</body></html>`))
	}))
	defer server.Close()

	page, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "Sniffed" || page.ContentType != "text/html" {
		t.Fatalf("page = %+v", page)
	}
}

func TestFetchRejectsBinaryContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G'})
	}))
	defer server.Close()

	_, err := testFetcher(t, FetchOptions{}).Fetch(context.Background(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "unsupported content type") {
		t.Fatalf("error = %v", err)
	}
}

func TestProxyAddressesAreExempt(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:3128")
	t.Setenv("HTTPS_PROXY", "https://proxy.example:8443")
	t.Setenv("ALL_PROXY", "")
	addrs := proxyAddressSet()
	if !addrs["127.0.0.1:3128"] || !addrs["proxy.example:8443"] {
		t.Fatalf("proxy addresses = %v", addrs)
	}
	// The host alone must not be exempt: that is the bug where a local
	// proxy made every loopback port reachable.
	if addrs["127.0.0.1"] {
		t.Fatalf("the bare host is exempt: %v", addrs)
	}
}
