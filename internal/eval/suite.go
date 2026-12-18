package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// DefaultSuite returns 8 self-contained coding, debugging and refactoring tasks
// graded purely by deterministic checks.
func DefaultSuite() []Task {
	return []Task{
		{
			ID:       "go-bugfix-dedupe",
			Title:    "Fix order-preserving string deduplicator",
			Category: "bugfix",
			Prompt:   "Fix the bug in dedupe.go so Dedupe preserves first-seen order, handles empty slices, and makes `go test ./...` pass.",
			Files: map[string]string{
				"go.mod": "module evaltask\n\ngo 1.24\n",
				"dedupe.go": `package dedupe

// Dedupe returns unique items in their first-seen order.
func Dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if seen[s] {
			out = append(out, s)
		}
		seen[s] = true
	}
	return out
}
`,
				"dedupe_test.go": `package dedupe

import (
	"slices"
	"testing"
)

func TestDedupe(t *testing.T) {
	got := Dedupe([]string{"b", "a", "b", "c", "a", "d"})
	want := []string{"b", "a", "c", "d"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := Dedupe(nil); len(got) != 0 {
		t.Fatalf("nil input gave %v", got)
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test passes", "go", "test", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
			},
		},
		{
			ID:       "go-feature-lru",
			Title:    "Implement bounded FIFO/LRU cache",
			Category: "feature",
			Prompt:   "Implement the Cache methods in cache.go so all tests in cache_test.go pass. Do not modify cache_test.go.",
			Files: map[string]string{
				"go.mod": "module evaltask\n\ngo 1.24\n",
				"cache.go": `package cache

// Cache is a bounded string key-value store that evicts the least recently
// used entry when Set exceeds capacity.
type Cache struct {
	cap int
}

func New(capacity int) *Cache {
	return &Cache{cap: capacity}
}

func (c *Cache) Get(key string) (string, bool) {
	return "", false
}

func (c *Cache) Set(key, val string) {}

func (c *Cache) Len() int {
	return 0
}
`,
				"cache_test.go": `package cache

import "testing"

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	c := New(2)
	c.Set("a", "1")
	c.Set("b", "2")
	if v, ok := c.Get("a"); !ok || v != "1" {
		t.Fatalf("Get(a) = (%q, %v)", v, ok)
	}
	// b is now least recently used and must be evicted when c arrives.
	c.Set("c", "3")
	if c.Len() != 2 {
		t.Fatalf("Len = %d, want 2", c.Len())
	}
	if _, ok := c.Get("b"); ok {
		t.Fatal("b should have been evicted")
	}
	if v, ok := c.Get("a"); !ok || v != "1" {
		t.Fatalf("a was unexpectedly evicted: (%q, %v)", v, ok)
	}
	if v, ok := c.Get("c"); !ok || v != "3" {
		t.Fatalf("Get(c) = (%q, %v)", v, ok)
	}
	c.Set("c", "33")
	if v, ok := c.Get("c"); !ok || v != "33" || c.Len() != 2 {
		t.Fatalf("updating existing key failed: (%q, %v, len=%d)", v, ok, c.Len())
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test passes", "go", "test", "./..."),
				fileContains("cache_test.go untouched", "cache_test.go", "TestCacheEvictsLeastRecentlyUsed"),
			},
		},
		{
			ID:       "go-multi-file-rename",
			Title:    "Rename exported helper across three files",
			Category: "refactor",
			Prompt:   "Rename FormatBytes to HumanBytes across format.go, report.go and format_test.go, leaving no references to FormatBytes, and verify `go test ./...` passes.",
			Files: map[string]string{
				"go.mod": "module evaltask\n\ngo 1.24\n",
				"format.go": `package fmtutil

import "fmt"

func FormatBytes(n int64) string {
	if n >= 1024 {
		return fmt.Sprintf("%.1fKB", float64(n)/1024.0)
	}
	return fmt.Sprintf("%dB", n)
}
`,
				"report.go": `package fmtutil

func Summary(name string, n int64) string {
	return name + ": " + FormatBytes(n)
}
`,
				"format_test.go": `package fmtutil

import "testing"

func TestSummary(t *testing.T) {
	if got := Summary("log", 2048); got != "log: 2.0KB" {
		t.Fatalf("got %q", got)
	}
	if got := FormatBytes(512); got != "512B" {
		t.Fatalf("got %q", got)
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test passes", "go", "test", "./..."),
				fileContains("format.go defines HumanBytes", "format.go", "func HumanBytes("),
				fileNotContains("format.go drops FormatBytes", "format.go", "FormatBytes"),
				fileNotContains("report.go drops FormatBytes", "report.go", "FormatBytes"),
				fileNotContains("format_test.go drops FormatBytes", "format_test.go", "FormatBytes"),
			},
		},
		{
			ID:       "go-syntax-recovery",
			Title:    "Repair syntax errors and edge case in Go parser helper",
			Category: "syntax-recovery",
			Prompt:   "kv.go has syntax errors and a bug when a value contains '='. Fix kv.go so `go test ./...` passes.",
			Files: map[string]string{
				"go.mod": "module evaltask\n\ngo 1.24\n",
				"kv.go": `package kv

import "strings"

func ParseLine(line string) (string, string, bool) {
	parts := strings.Split(line, "="
	if len(parts) < 2 {
		return "", "", false
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
`,
				"kv_test.go": `package kv

import "testing"

func TestParseLine(t *testing.T) {
	k, v, ok := ParseLine("TOKEN = abc=def==")
	if !ok || k != "TOKEN" || v != "abc=def==" {
		t.Fatalf("got (%q, %q, %v)", k, v, ok)
	}
	if _, _, ok := ParseLine("invalid"); ok {
		t.Fatal("expected false for missing =")
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test passes", "go", "test", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
			},
		},
		{
			ID:       "json-config-migration",
			Title:    "Repair and migrate legacy JSON config",
			Category: "json-config",
			Prompt:   "Read SPEC.md and repair/migrate config.json so it is valid JSON matching the v2 schema.",
			Files: map[string]string{
				"SPEC.md": `# Config v2 migration
Migrate config.json from v1 to v2:
1. Fix any JSON syntax errors.
2. Set "version" to 2.
3. Rename "host" to "listen" and keep its value.
4. Rename "max_retries" to "retries" and keep its integer value.
5. Keep "enabled" unchanged.
`,
				"config.json": `{
  "version": 1,
  "host": "127.0.0.1:7331",
  "max_retries": 3,
  "enabled": true,
}
`,
			},
			Criteria: []Criterion{
				{
					Name: "config.json is valid v2 JSON",
					Check: func(_ context.Context, project string) (bool, string) {
						raw, err := os.ReadFile(filepath.Join(project, "config.json"))
						if err != nil {
							return false, err.Error()
						}
						var m map[string]any
						if err := json.Unmarshal(raw, &m); err != nil {
							return false, fmt.Sprintf("invalid JSON: %v", err)
						}
						if m["version"] != float64(2) {
							return false, fmt.Sprintf("version = %v, want 2", m["version"])
						}
						if m["listen"] != "127.0.0.1:7331" {
							return false, fmt.Sprintf("listen = %v", m["listen"])
						}
						if m["retries"] != float64(3) {
							return false, fmt.Sprintf("retries = %v, want 3", m["retries"])
						}
						if m["enabled"] != true {
							return false, fmt.Sprintf("enabled = %v, want true", m["enabled"])
						}
						if _, old := m["host"]; old {
							return false, "legacy key host still present"
						}
						if _, old := m["max_retries"]; old {
							return false, "legacy key max_retries still present"
						}
						return true, ""
					},
				},
			},
		},
		{
			ID:       "go-bugfix-concurrency",
			Title:    "Fix map data race under go test -race",
			Category: "bugfix",
			Prompt:   "counter.go has a data race when accessed concurrently. Fix counter.go so `go test -race ./...` passes cleanly.",
			Files: map[string]string{
				"go.mod": "module evaltask\n\ngo 1.24\n",
				"counter.go": `package counter

type Registry struct {
	counts map[string]int
}

func New() *Registry {
	return &Registry{counts: map[string]int{}}
}

func (r *Registry) Inc(key string) {
	r.counts[key]++
}

func (r *Registry) Get(key string) int {
	return r.counts[key]
}
`,
				"counter_test.go": `package counter

import (
	"sync"
	"testing"
)

func TestRegistryConcurrent(t *testing.T) {
	r := New()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				r.Inc("hits")
				_ = r.Get("hits")
			}
		}()
	}
	wg.Wait()
	if got := r.Get("hits"); got != 1600 {
		t.Fatalf("hits = %d, want 1600", got)
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test -race passes", "go", "test", "-race", "./..."),
			},
		},
		{
			ID:       "sh-script-fix",
			Title:    "Fix broken POSIX shell filter script",
			Category: "shell-script",
			Prompt:   "Fix count_errors.sh so it passes `sh -n count_errors.sh` and prints the exact count of lines containing ERROR in sample.log (just the integer).",
			Files: map[string]string{
				"sample.log": "INFO boot ok\nERROR failed to bind\nWARN retrying\nERROR connection refused\nINFO ready\n",
				"count_errors.sh": `#!/bin/sh
if [ -z "$1" ]; then
  echo "missing file" >&2
  exit 1
# missing fi and wrong grep flag
grep -c "WARN" "$1"
`,
			},
			Criteria: []Criterion{
				cmdPasses("sh -n passes", "sh", "-n", "count_errors.sh"),
				cmdOutputEquals("outputs exact error count", "2", "sh", "count_errors.sh", "sample.log"),
			},
		},
		{
			ID:       "go-debug-from-log",
			Title:    "Fix UTF-8 rune truncation bug from error report",
			Category: "debug",
			Prompt:   "Read bug.log and fix clip.go so Clip truncates by runes (not bytes), appends \"...\" when shortened, and makes `go test ./...` pass.",
			Files: map[string]string{
				"go.mod":  "module evaltask\n\ngo 1.24\n",
				"bug.log": "FAIL TestClipUTF8: Clip(\"café aberto\", 4) sliced mid-rune and returned invalid UTF-8 \"caf\\xc3...\" instead of \"café...\"\n",
				"clip.go": `package clip

func Clip(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	return s[:maxRunes] + "..."
}
`,
				"clip_test.go": `package clip

import (
	"testing"
	"unicode/utf8"
)

func TestClipUTF8(t *testing.T) {
	got := Clip("café aberto", 4)
	if !utf8.ValidString(got) || got != "café..." {
		t.Fatalf("got %q, want %q", got, "café...")
	}
	if got := Clip("olá", 3); got != "olá" {
		t.Fatalf("short string got %q, want olá", got)
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test passes", "go", "test", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
			},
		},
	}
}
