package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebFetchExtractsReadableHTMLAndStripsBoilerplate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
	<title>Ronto &amp; Docs</title>
	<style>body { color: red; }</style>
	<script>console.log("ignore me")</script>
</head>
<body>
	<nav><a href="/">Home</a><a href="/pricing">Pricing</a></nav>
	<main>
		<h1>Getting Started</h1>
		<p>Install via <code>go build</code>.</p>
		<ul><li>Fast binary</li><li>Local models</li></ul>
	</main>
	<footer>Copyright 2026</footer>
</body>
</html>`))
	}))
	defer srv.Close()

	r := &Runner{OutputLimit: 16384, HTTP: srv.Client()}
	raw, _ := json.Marshal(WebFetchArgs{URL: srv.URL})
	res, err := r.WebFetch(context.Background(), raw)
	if err != nil {
		t.Fatalf("WebFetch: %v", err)
	}
	for _, want := range []string{"URL: " + srv.URL, "Title: Ronto & Docs", "# Getting Started", "Install via go build.", "- Fast binary", "- Local models"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output missing %q:\n%s", want, res.Output)
		}
	}
	for _, unwanted := range []string{"console.log", "color: red", "Pricing", "Copyright 2026"} {
		if strings.Contains(res.Output, unwanted) {
			t.Errorf("output kept stripped boilerplate %q:\n%s", unwanted, res.Output)
		}
	}
}

func TestWebFetchRawAndPlainTextAndBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Plain Markdown\n\n" + strings.Repeat("word ", 200)))
		case "/bin":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7"))
		case "/spa":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><head><script>" + strings.Repeat("x", 1500) + "</script></head><body><div id=\"root\"></div></body></html>"))
		}
	}))
	defer srv.Close()

	r := &Runner{OutputLimit: 16384, HTTP: srv.Client()}

	// Markdown passthrough with explicit char budget.
	raw, _ := json.Marshal(WebFetchArgs{URL: srv.URL + "/md", Chars: 120})
	res, err := r.WebFetch(context.Background(), raw)
	if err != nil {
		t.Fatalf("WebFetch /md: %v", err)
	}
	if !res.Truncated || !strings.Contains(res.Output, "[truncated to 120 chars]") || !strings.Contains(res.Output, "# Plain Markdown") {
		t.Fatalf("unexpected /md result: truncated=%v out=%q", res.Truncated, res.Output)
	}

	// Binary content rejected cleanly.
	raw, _ = json.Marshal(WebFetchArgs{URL: srv.URL + "/bin"})
	if _, err := r.WebFetch(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("expected binary rejection, got %v", err)
	}

	// JS-only shell warns honestly.
	raw, _ = json.Marshal(WebFetchArgs{URL: srv.URL + "/spa"})
	res, err = r.WebFetch(context.Background(), raw)
	if err != nil {
		t.Fatalf("WebFetch /spa: %v", err)
	}
	if !strings.Contains(res.Output, "JavaScript") {
		t.Fatalf("expected JS rendering warning:\n%s", res.Output)
	}

	// Non-HTTP schemes rejected.
	raw, _ = json.Marshal(WebFetchArgs{URL: "file:///etc/passwd"})
	if _, err := r.WebFetch(context.Background(), raw); err == nil {
		t.Fatal("expected file:// scheme rejection")
	}

	// Explicit render without a configured bridge returns a clear actionable error.
	raw, _ = json.Marshal(WebFetchArgs{URL: srv.URL + "/spa", Render: true})
	if _, err := r.WebFetch(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "browser bridge") {
		t.Fatalf("expected missing bridge error, got %v", err)
	}
}

func TestWebFetchBrowserBridgeExplicitAndAutoFallback(t *testing.T) {
	var bridgeCalls int
	var gotAuth string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bridgeCalls++
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"dados":{"titulo":"Rendered SPA","snapshot":"Live rendered dashboard content from headless Chromium."}}`))
	}))
	defer bridge.Close()

	spa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><script>" + strings.Repeat("x", 1500) + "</script></head><body><div id=\"app\"></div></body></html>"))
	}))
	defer spa.Close()

	r := &Runner{
		OutputLimit:    16384,
		HTTP:           spa.Client(),
		FetchBridgeURL: bridge.URL,
		FetchBridgeKey: "bridge-secret",
	}

	// Auto fallback when SPA shell returns no readable HTML.
	raw, _ := json.Marshal(WebFetchArgs{URL: spa.URL})
	res, err := r.WebFetch(context.Background(), raw)
	if err != nil {
		t.Fatalf("WebFetch auto-fallback: %v", err)
	}
	if bridgeCalls != 1 || gotAuth != "Bearer bridge-secret" || res.Meta["via"] != "bridge" ||
		!strings.Contains(res.Output, "Title: Rendered SPA") || !strings.Contains(res.Output, "Live rendered dashboard content") {
		t.Fatalf("unexpected auto-fallback result: calls=%d auth=%q meta=%v out=%q", bridgeCalls, gotAuth, res.Meta, res.Output)
	}

	// Explicit render=true goes directly to bridge.
	raw, _ = json.Marshal(WebFetchArgs{URL: spa.URL, Render: true})
	res, err = r.WebFetch(context.Background(), raw)
	if err != nil {
		t.Fatalf("WebFetch render=true: %v", err)
	}
	if bridgeCalls != 2 || res.Meta["via"] != "bridge" {
		t.Fatalf("explicit render did not hit bridge: calls=%d meta=%v", bridgeCalls, res.Meta)
	}
}
