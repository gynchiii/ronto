package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSearXNGSearchParsesResultsAndRespectsBudgets(t *testing.T) {
	var gotQuery, gotFormat, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			t.Errorf("path = %q, want /search", r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("q")
		gotFormat = r.URL.Query().Get("format")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"results": [
				{"url": "", "title": "Broken", "content": "missing url"},
				{"url": "https://go.dev/doc", "title": "Go Docs", "content": "` + strings.Repeat("a", 500) + `", "publishedDate": "2026-11-01"},
				{"url": "https://example.org/p", "title": "", "content": "Second snippet"},
				{"url": "https://example.org/third", "title": "Ignored", "content": "Over hit cap"}
			]
		}`))
	}))
	defer srv.Close()

	p := NewProviders()
	prov, err := p.For(NameSearXNG, srv.URL, "secret-token")
	if err != nil {
		t.Fatalf("For: %v", err)
	}
	if prov.Name() != NameSearXNG {
		t.Fatalf("Name = %q, want searxng", prov.Name())
	}

	res, err := prov.Search(context.Background(), Query{Text: "golang stdlib", Hits: 2, Chars: 200})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotQuery != "golang stdlib" || gotFormat != "json" || gotAuth != "Bearer secret-token" {
		t.Fatalf("request params q=%q format=%q auth=%q", gotQuery, gotFormat, gotAuth)
	}
	if res.Dropped != 1 || len(res.Hits) != 2 {
		t.Fatalf("dropped=%d hits=%d, want 1 and 2", res.Dropped, len(res.Hits))
	}
	if res.Hits[0].Title != "Go Docs" || len(res.Hits[0].Body) != 100 || res.Hits[0].Published != "2026-11-01" {
		t.Fatalf("hit[0] = %+v", res.Hits[0])
	}
	if res.Hits[1].Title != "https://example.org/p" || res.Hits[1].Body != "Second snippet" {
		t.Fatalf("hit[1] = %+v", res.Hits[1])
	}
}

func TestSearXNGCheckWorksWithoutAPIKey(t *testing.T) {
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()

	p := NewProviders()
	prov, err := p.For(NameSearXNG, srv.URL, "")
	if err != nil {
		t.Fatalf("For: %v", err)
	}
	if err := prov.Check(context.Background()); err != nil {
		t.Fatalf("Check without key failed: %v", err)
	}
	if authHeader != "" {
		t.Fatalf("sent Authorization header without key: %q", authHeader)
	}
}

func TestSearXNGTimeRangeMapping(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		since string
		want  string
	}{
		{"", ""},
		{"2026-12-18", "day"},
		{"2026-12-14", "week"},
		{"2026-11-25", "month"},
		{"2026-03-01", "year"},
		{"2020-01-01", ""},
	}
	for _, tc := range cases {
		if got := searxngTimeRange(tc.since, now); got != tc.want {
			t.Errorf("searxngTimeRange(%q) = %q, want %q", tc.since, got, tc.want)
		}
	}
}
