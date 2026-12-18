package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// searxng queries a self-hosted SearXNG instance over its JSON search API.
type searxng struct {
	baseURL string
	key     string
	http    *http.Client
}

func (s *searxng) Name() Name { return NameSearXNG }

type searxngResponse struct {
	Results []searxngHit `json:"results"`
}

type searxngHit struct {
	URL           string `json:"url"`
	Title         string `json:"title"`
	Content       string `json:"content"`
	PublishedDate string `json:"publishedDate"`
}

// Search queries SearXNG's /search?format=json endpoint and trims snippets to
// fit the query's character budget.
func (s *searxng) Search(ctx context.Context, q Query) (*Results, error) {
	if strings.TrimSpace(q.Text) == "" {
		return nil, errors.New("query is required")
	}
	decoded, err := s.get(ctx, strings.TrimSpace(q.Text), searxngTimeRange(q.Since, time.Now()))
	if err != nil {
		return nil, err
	}

	mode := ModeExcerpts
	if q.Full {
		mode = ModeFull
	}
	out := &Results{Mode: mode, Chars: q.Chars}

	limit := q.Hits
	if limit <= 0 {
		limit = len(decoded.Results)
	}

	var valid []searxngHit
	for _, r := range decoded.Results {
		if len(valid) >= limit {
			break
		}
		if strings.TrimSpace(r.URL) == "" {
			out.Dropped++
			continue
		}
		valid = append(valid, r)
	}

	share := perPage(q.Chars, len(valid))
	for _, r := range valid {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = strings.TrimSpace(r.URL)
		}
		body := strings.TrimSpace(r.Content)
		if share > 0 && len(body) > share {
			body = trimUTF8(body, share)
		}
		out.Hits = append(out.Hits, Hit{
			Title:     title,
			URL:       strings.TrimSpace(r.URL),
			Body:      body,
			Published: strings.TrimSpace(r.PublishedDate),
		})
	}
	return out, nil
}

// Check runs a minimal JSON query to verify the SearXNG endpoint responds.
func (s *searxng) Check(ctx context.Context) error {
	_, err := s.get(ctx, "ping", "")
	return err
}

func (s *searxng) get(ctx context.Context, query, timeRange string) (*searxngResponse, error) {
	u, err := url.Parse(strings.TrimSuffix(s.baseURL, "/") + "/search")
	if err != nil {
		return nil, fmt.Errorf("build search request: %w", err)
	}
	params := u.Query()
	params.Set("format", "json")
	params.Set("q", query)
	if timeRange != "" {
		params.Set("time_range", timeRange)
	}
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build search request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if s.key != "" {
		req.Header.Set("Authorization", "Bearer "+s.key)
	}

	client := s.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search %s: %w", u.Redacted(), err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read search response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search returned %s: %s", resp.Status, reason(raw))
	}

	var decoded searxngResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("search response was not the expected JSON shape (check that JSON format is enabled in SearXNG): %w", err)
	}
	return &decoded, nil
}

// searxngTimeRange maps an ISO date bound to SearXNG's closest time_range value.
func searxngTimeRange(since string, now time.Time) string {
	since = strings.TrimSpace(since)
	if since == "" {
		return ""
	}
	t, err := time.Parse("2006-01-02", since)
	if err != nil {
		return ""
	}
	age := now.Sub(t)
	switch {
	case age <= 24*time.Hour:
		return "day"
	case age <= 7*24*time.Hour:
		return "week"
	case age <= 31*24*time.Hour:
		return "month"
	case age <= 366*24*time.Hour:
		return "year"
	default:
		return ""
	}
}

func trimUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\n\r")
}
