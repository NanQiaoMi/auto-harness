package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBraveSearch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		if got := r.Header.Get("X-Subscription-Token"); got != "key" {
			t.Errorf("token = %q", got)
		}
		if got := r.URL.Query().Get("q"); got != "go generics" {
			t.Errorf("q = %q", got)
		}
		if got := r.URL.Query().Get("count"); got != "3" {
			t.Errorf("count = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"web":{"results":[
			{"title":"Generics","url":"https://go.dev/blog/generics","description":"An introduction."},
			{"title":"Empty","url":"","description":"dropped"}
		]}}`))
	}))
	defer server.Close()

	searcher, err := NewBraveSearch(SearchOptions{APIKey: "key", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	results, err := searcher.Search(context.Background(), "go generics", 3)
	if err != nil {
		t.Fatal(err)
	}
	if searcher.Name() != "brave" {
		t.Fatalf("name = %s", searcher.Name())
	}
	if len(results) != 1 || results[0].URL != "https://go.dev/blog/generics" || results[0].Snippet != "An introduction." {
		t.Fatalf("results = %+v", results)
	}
}

func TestTavilySearch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer key" {
			t.Errorf("authorization = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("body: %v", err)
		}
		if body["query"] != "rust" || body["max_results"] != float64(2) {
			t.Errorf("body = %v", body)
		}
		_, _ = w.Write([]byte(`{"results":[
			{"title":"Rust","url":"https://www.rust-lang.org/","content":"  Fast   and safe. "}
		]}`))
	}))
	defer server.Close()

	searcher, err := NewTavilySearch(SearchOptions{APIKey: "key", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	results, err := searcher.Search(context.Background(), "rust", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Snippet != "Fast and safe." {
		t.Fatalf("results = %+v", results)
	}
}

func TestSerpAPISearch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("engine") != "google" || query.Get("api_key") != "key" || query.Get("num") != "4" {
			t.Errorf("query = %v", query)
		}
		_, _ = w.Write([]byte(`{"organic_results":[
			{"title":"A","link":"https://a.example/","snippet":"a"},
			{"title":"B","link":"https://b.example/","snippet":"b"},
			{"title":"C","link":"https://c.example/","snippet":"c"}
		]}`))
	}))
	defer server.Close()

	searcher, err := NewSerpAPISearch(SearchOptions{APIKey: "key", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	results, err := searcher.Search(context.Background(), "q", 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 || results[1].URL != "https://b.example/" {
		t.Fatalf("results = %+v", results)
	}
}

func TestSearchRequiresKey(t *testing.T) {
	if _, err := NewBraveSearch(SearchOptions{}); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("error = %v", err)
	}
	if _, err := NewTavilySearch(SearchOptions{}); err == nil {
		t.Fatal("tavily accepted an empty key")
	}
	if _, err := NewSerpAPISearch(SearchOptions{}); err == nil {
		t.Fatal("serpapi accepted an empty key")
	}
}

func TestSearchReportsHTTPErrorBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer server.Close()

	searcher, err := NewBraveSearch(SearchOptions{APIKey: "key", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = searcher.Search(context.Background(), "q", 1)
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("error = %v", err)
	}
}

func TestSerpAPIReportsProviderError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"error":"quota exceeded"}`))
	}))
	defer server.Close()

	searcher, err := NewSerpAPISearch(SearchOptions{APIKey: "key", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = searcher.Search(context.Background(), "q", 1)
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("error = %v", err)
	}
}

func TestSearchTrimsToCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"organic_results":[
			{"title":"A","link":"https://a.example/","snippet":"a"},
			{"title":"B","link":"https://b.example/","snippet":"b"},
			{"title":"C","link":"https://c.example/","snippet":"c"}
		]}`))
	}))
	defer server.Close()

	searcher, err := NewSerpAPISearch(SearchOptions{APIKey: "key", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	results, err := searcher.Search(context.Background(), "q", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
}
