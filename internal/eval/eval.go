// Package eval runs deterministic coding benchmarks against Ronto's agent
// engine and records JSONL traces for Meta-Harness style iterative evolution.
package eval

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gynchiii/ronto/internal/agent"
	"github.com/gynchiii/ronto/internal/config"
	"github.com/gynchiii/ronto/internal/llm"
	_ "github.com/gynchiii/ronto/internal/llm/backend"
	"github.com/gynchiii/ronto/internal/perms"
	"github.com/gynchiii/ronto/internal/search"
	"github.com/gynchiii/ronto/internal/store"
)

// Criterion checks one deterministic requirement inside a task's workspace
// after the agent finishes its turn.
type Criterion struct {
	Name  string
	Check func(ctx context.Context, project string) (bool, string)
}

// Task is one self-contained benchmark problem with initial fixture files, a
// user prompt, and deterministic grading criteria.
type Task struct {
	ID       string
	Title    string
	Category string
	Files    map[string]string
	Prompt   string
	Criteria []Criterion
}

// Config configures one evaluation run against a reachable model server.
type Config struct {
	URL          string
	Key          string
	Protocol     config.Protocol
	Model        string
	Effort       string
	Trials       int
	TaskTimeout  time.Duration
	MaxToolCalls int
	OutPath      string
}

// CriterionResult is the deterministic outcome of one rubric criterion.
type CriterionResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// TraceEntry is one compact transcript step recorded for failure analysis.
type TraceEntry struct {
	Seq       int64  `json:"seq"`
	Kind      string `json:"kind"`
	ToolName  string `json:"tool_name,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Error     bool   `json:"error,omitempty"`
	Content   string `json:"content,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// RunResult is one JSONL record capturing metrics, grading, and trace entries
// for a single (task, trial) execution.
type RunResult struct {
	RunID             string            `json:"run_id"`
	Timestamp         time.Time         `json:"timestamp"`
	TaskID            string            `json:"task_id"`
	Category          string            `json:"category"`
	Trial             int               `json:"trial"`
	Model             string            `json:"model"`
	Protocol          string            `json:"protocol"`
	AllPassed         bool              `json:"all_passed"`
	CriteriaPassed    int               `json:"criteria_passed"`
	CriteriaTotal     int               `json:"criteria_total"`
	Criteria          []CriterionResult `json:"criteria"`
	DurationMs        int64             `json:"duration_ms"`
	ToolCalls         int               `json:"tool_calls"`
	ToolsByName       map[string]int    `json:"tools_by_name,omitempty"`
	ToolErrors        int               `json:"tool_errors"`
	DiagnosticsCaught int               `json:"diagnostics_caught"`
	RepeatWarnings    int               `json:"repeat_warnings"`
	PromptTokens      int               `json:"prompt_tokens"`
	CachedTokens      int               `json:"cached_tokens"`
	CompletionTokens  int               `json:"completion_tokens"`
	CacheHitPct       float64           `json:"cache_hit_pct"`
	Error             string            `json:"error,omitempty"`
	Trace             []TraceEntry      `json:"trace,omitempty"`
}

// Summary aggregates a JSONL trace file into all-pass rate, pooled criterion
// pass rate, and efficiency metrics.
type Summary struct {
	Runs              int
	AllPassed         int
	CriteriaPassed    int
	CriteriaTotal     int
	AllPassRate       float64
	PooledPassRate    float64
	AvgDurationMs     float64
	AvgToolCalls      float64
	TotalToolErrors   int
	DiagnosticsCaught int
	RepeatWarnings    int
	DedicatedEditRuns int
	PromptTokens      int
	CachedTokens      int
	CompletionTokens  int
	CacheHitPct       float64
	ByTask            map[string]TaskSummary
}

// TaskSummary holds per-task pass metrics across trials.
type TaskSummary struct {
	Runs           int
	AllPassed      int
	CriteriaPassed int
	CriteriaTotal  int
}

type noopHub struct {
	mu     sync.Mutex
	doneCh chan struct{}
	closed bool
}

func newNoopHub() *noopHub {
	return &noopHub{doneCh: make(chan struct{})}
}

func (h *noopHub) Publish(_ string, e agent.Event) {
	if e.Type == "done" || e.Type == "stopped" || e.Type == "error" {
		h.mu.Lock()
		if !h.closed {
			h.closed = true
			close(h.doneCh)
		}
		h.mu.Unlock()
	}
}

// RunTask executes one task inside an isolated temp project and temp ~/.ronto
// home, grades every criterion deterministically, and returns its trace record.
func RunTask(ctx context.Context, cfg Config, task Task, runID string, trial int) RunResult {
	started := time.Now()
	res := RunResult{
		RunID:         runID,
		Timestamp:     started.UTC(),
		TaskID:        task.ID,
		Category:      task.Category,
		Trial:         trial,
		Model:         cfg.Model,
		Protocol:      string(cfg.Protocol),
		CriteriaTotal: len(task.Criteria),
		ToolsByName:   map[string]int{},
	}

	timeout := cfg.TaskTimeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rootDir, err := os.MkdirTemp("", "ronto-eval-*")
	if err != nil {
		res.Error = fmt.Sprintf("create temp dir: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}
	defer os.RemoveAll(rootDir)

	homeDir := filepath.Join(rootDir, "home")
	projDir := filepath.Join(rootDir, "project")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		res.Error = fmt.Sprintf("create project dir: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}
	for rel, content := range task.Files {
		dst := filepath.Join(projDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			res.Error = fmt.Sprintf("write fixture dir %s: %v", rel, err)
			res.DurationMs = time.Since(started).Milliseconds()
			return res
		}
		if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			res.Error = fmt.Sprintf("write fixture %s: %v", rel, err)
			res.DurationMs = time.Since(started).Milliseconds()
			return res
		}
	}

	paths := config.DiscoverPathsIn(homeDir)
	if err := paths.EnsureDirs(); err != nil {
		res.Error = fmt.Sprintf("init eval state: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}
	cfgStore, err := config.Open(paths)
	if err != nil {
		res.Error = fmt.Sprintf("open config: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}
	proto := cfg.Protocol
	if proto == "" {
		proto = config.Protocol(llm.DefaultProtocol())
	}
	maxCalls := cfg.MaxToolCalls
	if maxCalls <= 0 {
		maxCalls = 30
	}
	ag := config.DefaultAgent()
	ag.ID = "agt_eval"
	ag.Name = "Eval"
	ag.Enabled = true
	ag.URL = cfg.URL
	ag.Key = cfg.Key
	ag.Protocol = proto
	ag.Model = cfg.Model
	ag.Effort = config.Effort(cfg.Effort)

	if _, err := cfgStore.Update(func(c *config.Config) {
		c.Mode = config.ModeFull
		c.Toolset = config.ToolsetFull
		c.MaxToolCalls = maxCalls
		c.Projects = []string{projDir}
		c.Agents = []config.Agent{ag}
		c.AgentID = ag.ID
	}); err != nil {
		res.Error = fmt.Sprintf("configure eval engine: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}

	sessions, err := store.Open(paths.Sessions)
	if err != nil {
		res.Error = fmt.Sprintf("open sessions: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}
	blobs, err := store.OpenFiles(paths.Files)
	if err != nil {
		res.Error = fmt.Sprintf("open files: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}

	hub := newNoopHub()
	broker := perms.New(cfgStore, func(string, perms.Request) {})
	engine := agent.NewEngine(tctx, cfgStore, sessions, blobs, agent.Clients{Pool: llm.NewPool()}, search.NewProviders(), broker, hub)

	sess, err := engine.Create(projDir)
	if err != nil {
		res.Error = fmt.Sprintf("create session: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}
	if _, err := engine.Send(sess.ID, task.Prompt, nil); err != nil {
		res.Error = fmt.Sprintf("send prompt: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res
	}

	select {
	case <-hub.doneCh:
	case <-tctx.Done():
		engine.Stop(sess.ID)
		res.Error = fmt.Sprintf("task timed out after %s", timeout)
	}
	engine.Wait(5 * time.Second)

	// Collect transcript metrics and compact trace entries.
	if saved, err := sessions.Load(sess.ID); err == nil {
		collectSessionMetrics(&res, saved)
	}

	// Grade deterministic criteria regardless of turn error so partial progress is measured.
	allPass := len(task.Criteria) > 0
	for _, crit := range task.Criteria {
		ok, detail := crit.Check(tctx, projDir)
		res.Criteria = append(res.Criteria, CriterionResult{
			Name:   crit.Name,
			Passed: ok,
			Detail: detail,
		})
		if ok {
			res.CriteriaPassed++
		} else {
			allPass = false
		}
	}
	res.AllPassed = allPass && res.Error == ""
	res.DurationMs = time.Since(started).Milliseconds()
	return res
}

func collectSessionMetrics(res *RunResult, doc *store.Session) {
	if doc == nil {
		return
	}
	for _, e := range doc.Entries {
		if e.Usage != nil && e.Usage.Reported {
			res.PromptTokens += e.Usage.Prompt
			res.CompletionTokens += e.Usage.Completion
			if e.Usage.Cached != nil {
				res.CachedTokens += *e.Usage.Cached
			}
		}
		if e.Kind == "tool" {
			res.ToolCalls++
			res.ToolsByName[e.ToolName]++
			isErr := false
			if b, ok := e.Meta["error"].(bool); ok && b {
				isErr = true
				res.ToolErrors++
			}
			if e.ExitCode != nil && *e.ExitCode != 0 {
				isErr = true
				res.ToolErrors++
			}
			if d := metaInt(e.Meta["diagnostics"]); d > 0 {
				res.DiagnosticsCaught += d
			}
			if note, ok := e.Meta["note"].(string); ok && strings.Contains(note, "in a row") {
				res.RepeatWarnings++
			}
			res.Trace = append(res.Trace, TraceEntry{
				Seq:       int64(e.Seq),
				Kind:      e.Kind,
				ToolName:  e.ToolName,
				ExitCode:  e.ExitCode,
				Error:     isErr,
				Content:   clipTrace(e.Content, 400),
				Truncated: e.Truncated,
			})
			continue
		}
		if e.Kind == "assistant" || e.Kind == "error" {
			if e.Kind == "error" && res.Error == "" {
				res.Error = e.Content
			}
			res.Trace = append(res.Trace, TraceEntry{
				Seq:     int64(e.Seq),
				Kind:    e.Kind,
				Content: clipTrace(e.Content, 400),
			})
		}
	}
	if res.PromptTokens > 0 {
		res.CacheHitPct = float64(res.CachedTokens) * 100.0 / float64(res.PromptTokens)
	}
}

func metaInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case int64:
		return int(n)
	}
	return 0
}

func clipTrace(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	return s[:maxChars] + "..."
}

// WriteJSONL appends one RunResult as a single JSON line.
func WriteJSONL(w io.Writer, r RunResult) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", raw)
	return err
}

// ReadJSONL decodes every non-empty JSONL RunResult from path.
func ReadJSONL(path string) ([]RunResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []RunResult
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r RunResult
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("parse trace line: %w", err)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Summarize computes aggregate all-pass, pooled criterion pass, and efficiency
// statistics across a slice of RunResults.
func Summarize(runs []RunResult) Summary {
	s := Summary{Runs: len(runs), ByTask: map[string]TaskSummary{}}
	if len(runs) == 0 {
		return s
	}
	var totalMs int64
	var totalTools int
	for _, r := range runs {
		if r.AllPassed {
			s.AllPassed++
		}
		s.CriteriaPassed += r.CriteriaPassed
		s.CriteriaTotal += r.CriteriaTotal
		totalMs += r.DurationMs
		totalTools += r.ToolCalls
		s.TotalToolErrors += r.ToolErrors
		s.DiagnosticsCaught += r.DiagnosticsCaught
		s.RepeatWarnings += r.RepeatWarnings
		if r.ToolsByName["edit"]+r.ToolsByName["write"] > 0 {
			s.DedicatedEditRuns++
		}
		s.PromptTokens += r.PromptTokens
		s.CachedTokens += r.CachedTokens
		s.CompletionTokens += r.CompletionTokens

		ts := s.ByTask[r.TaskID]
		ts.Runs++
		if r.AllPassed {
			ts.AllPassed++
		}
		ts.CriteriaPassed += r.CriteriaPassed
		ts.CriteriaTotal += r.CriteriaTotal
		s.ByTask[r.TaskID] = ts
	}
	s.AllPassRate = float64(s.AllPassed) * 100.0 / float64(s.Runs)
	if s.CriteriaTotal > 0 {
		s.PooledPassRate = float64(s.CriteriaPassed) * 100.0 / float64(s.CriteriaTotal)
	}
	s.AvgDurationMs = float64(totalMs) / float64(s.Runs)
	s.AvgToolCalls = float64(totalTools) / float64(s.Runs)
	if s.PromptTokens > 0 {
		s.CacheHitPct = float64(s.CachedTokens) * 100.0 / float64(s.PromptTokens)
	}
	return s
}

// FormatCompare renders a readable side-by-side comparison between baseline and
// candidate evaluation runs.
func FormatCompare(baseLabel string, base Summary, candLabel string, cand Summary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Baseline : %s (%d runs)\n", baseLabel, base.Runs)
	fmt.Fprintf(&b, "Candidate: %s (%d runs)\n\n", candLabel, cand.Runs)
	fmt.Fprintf(&b, "Metric                 Baseline    Candidate   Delta\n")
	fmt.Fprintf(&b, "---------------------------------------------------------\n")
	fmt.Fprintf(&b, "All-pass rate          %6.1f%%     %6.1f%%     %+6.1f%%\n", base.AllPassRate, cand.AllPassRate, cand.AllPassRate-base.AllPassRate)
	fmt.Fprintf(&b, "Pooled criterion rate  %6.1f%%     %6.1f%%     %+6.1f%%\n", base.PooledPassRate, cand.PooledPassRate, cand.PooledPassRate-base.PooledPassRate)
	fmt.Fprintf(&b, "Avg tool calls         %7.1f     %7.1f     %+7.1f\n", base.AvgToolCalls, cand.AvgToolCalls, cand.AvgToolCalls-base.AvgToolCalls)
	fmt.Fprintf(&b, "Tool errors            %7d     %7d     %+7d\n", base.TotalToolErrors, cand.TotalToolErrors, cand.TotalToolErrors-base.TotalToolErrors)
	fmt.Fprintf(&b, "Diagnostics caught     %7d     %7d     %+7d\n", base.DiagnosticsCaught, cand.DiagnosticsCaught, cand.DiagnosticsCaught-base.DiagnosticsCaught)
	fmt.Fprintf(&b, "Runs using edit/write  %4d/%-2d     %4d/%-2d     %+7d\n", base.DedicatedEditRuns, base.Runs, cand.DedicatedEditRuns, cand.Runs, cand.DedicatedEditRuns-base.DedicatedEditRuns)
	fmt.Fprintf(&b, "KV cache hit rate      %6.1f%%     %6.1f%%     %+6.1f%%\n", base.CacheHitPct, cand.CacheHitPct, cand.CacheHitPct-base.CacheHitPct)
	fmt.Fprintf(&b, "Avg duration (ms)      %7.0f     %7.0f     %+7.0f\n", base.AvgDurationMs, cand.AvgDurationMs, cand.AvgDurationMs-base.AvgDurationMs)

	tasks := map[string]bool{}
	for id := range base.ByTask {
		tasks[id] = true
	}
	for id := range cand.ByTask {
		tasks[id] = true
	}
	var ids []string
	for id := range tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		fmt.Fprintf(&b, "\nPer-task pooled criteria:\n")
		for _, id := range ids {
			bt, ct := base.ByTask[id], cand.ByTask[id]
			fmt.Fprintf(&b, "  %-24s %d/%d -> %d/%d\n", id, bt.CriteriaPassed, bt.CriteriaTotal, ct.CriteriaPassed, ct.CriteriaTotal)
		}
	}
	return b.String()
}

// Helper checks for deterministic criteria.

func cmdPasses(name string, args ...string) Criterion {
	return Criterion{
		Name: name,
		Check: func(ctx context.Context, project string) (bool, string) {
			cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(cctx, args[0], args[1:]...)
			cmd.Dir = project
			out, err := cmd.CombinedOutput()
			if err != nil {
				return false, clipTrace(strings.TrimSpace(string(out)), 240)
			}
			return true, ""
		},
	}
}

func cmdOutputEquals(name, want string, args ...string) Criterion {
	return Criterion{
		Name: name,
		Check: func(ctx context.Context, project string) (bool, string) {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(cctx, args[0], args[1:]...)
			cmd.Dir = project
			out, err := cmd.CombinedOutput()
			got := strings.TrimSpace(string(out))
			if err != nil {
				return false, fmt.Sprintf("exit error: %v (%s)", err, clipTrace(got, 180))
			}
			if got != strings.TrimSpace(want) {
				return false, fmt.Sprintf("got %q, want %q", got, strings.TrimSpace(want))
			}
			return true, ""
		},
	}
}

func fileContains(name, rel, substr string) Criterion {
	return Criterion{
		Name: name,
		Check: func(_ context.Context, project string) (bool, string) {
			raw, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(rel)))
			if err != nil {
				return false, err.Error()
			}
			if !strings.Contains(string(raw), substr) {
				return false, fmt.Sprintf("%s missing %q", rel, substr)
			}
			return true, ""
		},
	}
}

func fileNotContains(name, rel, substr string) Criterion {
	return Criterion{
		Name: name,
		Check: func(_ context.Context, project string) (bool, string) {
			raw, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(rel)))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return true, ""
				}
				return false, err.Error()
			}
			if strings.Contains(string(raw), substr) {
				return false, fmt.Sprintf("%s still contains %q", rel, substr)
			}
			return true, ""
		},
	}
}
