package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gynchiii/ronto/internal/config"
)

func TestDefaultSuiteFixturesStartFailing(t *testing.T) {
	suite, err := SuiteByName("all")
	if err != nil {
		t.Fatalf("SuiteByName(all): %v", err)
	}
	if len(suite) < 14 {
		t.Fatalf("all suite has %d tasks, want at least 14", len(suite))
	}
	seen := map[string]bool{}
	for _, task := range suite {
		if task.ID == "" || seen[task.ID] {
			t.Fatalf("invalid or duplicate task id %q", task.ID)
		}
		seen[task.ID] = true
		if len(task.Criteria) == 0 {
			t.Fatalf("task %s has no criteria", task.ID)
		}
		dir := t.TempDir()
		for rel, body := range task.Files {
			dst := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		passedAll := true
		for _, c := range task.Criteria {
			ok, _ := c.Check(context.Background(), dir)
			if !ok {
				passedAll = false
				break
			}
		}
		if passedAll {
			t.Errorf("task %s already passes before the agent runs", task.ID)
		}
	}
}

func TestRunTaskEndToEndAndJSONLCompare(t *testing.T) {
	// Mock OpenAI chat server: turn 1 reads config.json, turn 2 fixes it with
	// write, turn 3 answers done.
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"mock-local"}]}`))
			return
		}
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		rawReq, _ := json.Marshal(reqBody)
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(rawReq), "Give the task quoted below a title.") {
			writeSSEText(w, "Migrate config to v2", 50, 0, 5)
			return
		}
		n := step.Add(1)
		switch n {
		case 1:
			args, _ := json.Marshal(map[string]any{"path": "config.json"})
			writeSSEToolCall(w, "call_1", "read", string(args), 500, 0, 20)
		case 2:
			fixed := "{\n  \"version\": 2,\n  \"listen\": \"127.0.0.1:7331\",\n  \"retries\": 3,\n  \"enabled\": true\n}\n"
			args, _ := json.Marshal(map[string]any{"path": "config.json", "content": fixed})
			writeSSEToolCall(w, "call_2", "write", string(args), 700, 500, 60)
		default:
			writeSSEText(w, "Migrated config.json to v2.", 800, 700, 15)
		}
	}))
	defer srv.Close()

	var task Task
	for _, tk := range DefaultSuite() {
		if tk.ID == "json-config-migration" {
			task = tk
			break
		}
	}

	res := RunTask(context.Background(), Config{
		URL:         srv.URL,
		Protocol:    config.Protocol("chat"),
		Model:       "mock-local",
		TaskTimeout: 30 * time.Second,
	}, task, "run_test", 1)

	if !res.AllPassed || res.CriteriaPassed != res.CriteriaTotal {
		t.Fatalf("expected task pass, got %+v", res)
	}
	if res.ToolCalls != 2 || res.ToolsByName["read"] != 1 || res.ToolsByName["write"] != 1 {
		t.Fatalf("unexpected tool counts: %+v", res.ToolsByName)
	}
	if res.PromptTokens == 0 || res.CachedTokens == 0 || res.CacheHitPct <= 0 {
		t.Fatalf("expected cache usage telemetry, got prompt=%d cached=%d pct=%.1f", res.PromptTokens, res.CachedTokens, res.CacheHitPct)
	}

	// JSONL round-trip and compare formatting.
	tmp := t.TempDir()
	basePath := filepath.Join(tmp, "base.jsonl")
	candPath := filepath.Join(tmp, "cand.jsonl")

	f1, _ := os.Create(basePath)
	failRes := res
	failRes.AllPassed = false
	failRes.CriteriaPassed = 0
	if err := WriteJSONL(f1, failRes); err != nil {
		t.Fatal(err)
	}
	f1.Close()

	f2, _ := os.Create(candPath)
	if err := WriteJSONL(f2, res); err != nil {
		t.Fatal(err)
	}
	f2.Close()

	bRuns, err := ReadJSONL(basePath)
	if err != nil || len(bRuns) != 1 {
		t.Fatalf("ReadJSONL base = (%d, %v)", len(bRuns), err)
	}
	cRuns, err := ReadJSONL(candPath)
	if err != nil || len(cRuns) != 1 {
		t.Fatalf("ReadJSONL cand = (%d, %v)", len(cRuns), err)
	}

	report := FormatCompare("base.jsonl", Summarize(bRuns), "cand.jsonl", Summarize(cRuns))
	for _, want := range []string{"All-pass rate", "Pooled criterion rate", "KV cache hit rate", "json-config-migration"} {
		if !strings.Contains(report, want) {
			t.Errorf("compare report missing %q:\n%s", want, report)
		}
	}
}

func writeSSEToolCall(w http.ResponseWriter, id, name, args string, promptTok, cachedTok, compTok int) {
	chunk := map[string]any{
		"choices": []map[string]any{{
			"delta": map[string]any{
				"tool_calls": []map[string]any{{
					"index": 0,
					"id":    id,
					"type":  "function",
					"function": map[string]any{
						"name":      name,
						"arguments": args,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{
			"prompt_tokens":     promptTok,
			"completion_tokens": compTok,
			"prompt_tokens_details": map[string]any{
				"cached_tokens": cachedTok,
			},
		},
	}
	raw, _ := json.Marshal(chunk)
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", raw)
}

func writeSSEText(w http.ResponseWriter, text string, promptTok, cachedTok, compTok int) {
	chunk := map[string]any{
		"choices": []map[string]any{{
			"delta":         map[string]any{"content": text},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     promptTok,
			"completion_tokens": compTok,
			"prompt_tokens_details": map[string]any{
				"cached_tokens": cachedTok,
			},
		},
	}
	raw, _ := json.Marshal(chunk)
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", raw)
}
