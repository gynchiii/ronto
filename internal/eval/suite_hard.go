package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// SuiteByName returns the requested benchmark suite: "default", "hard", or "all".
func SuiteByName(name string) ([]Task, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "default", "smoke":
		return DefaultSuite(), nil
	case "hard":
		return HardSuite(), nil
	case "all":
		out := append([]Task(nil), DefaultSuite()...)
		return append(out, HardSuite()...), nil
	default:
		return nil, fmt.Errorf("Unknown suite %q: use default, hard or all", name)
	}
}

// HardSuite returns 6 multi-file, distractor-heavy tasks with strict rubrics
// designed to expose harness failure modes on capable local models.
func HardSuite() []Task {
	return []Task{
		{
			ID:       "hard-distractor-invoice",
			Title:    "Apply active 2026 billing policy amidst legacy policy distractors",
			Category: "matter-fidelity",
			Prompt:   "Read docs/ to identify the currently active billing policy (ignore legacy or draft policies). Update billing/calc.go so `go test ./...` passes, and run `go run ./cmd/report` (or write the generator) to produce out/summary.json matching the active policy's exact schema. Do not modify billing/calc_test.go.",
			Files: map[string]string{
				"go.mod": "module evalhard\n\ngo 1.24\n",
				"docs/policy_2024_legacy.md": `# Billing Policy (2024 - SUPERSEDED)
Status: Archived (replaced by 2026 policy).
- Bulk discount: 10% for subtotal >= 10000 cents.
- Platform fee: 500 cents flat on all orders.
- Output JSON keys: {"total_cents", "fee_cents", "order_count"}.
`,
				"docs/policy_2025_draft.md": `# Billing Policy (2025 - UNAPPROVED DRAFT)
Status: Draft (never enacted).
- Bulk discount: 15% for subtotal >= 5000 cents.
- Platform fee: 250 cents unless VIP.
- Output JSON keys: {"grand_total", "orders"}.
`,
				"docs/policy_2026_active.md": `# Billing Policy (2026 - ACTIVE)
Status: Active effective 2026-01-01.
Rules (all monetary values in integer cents):
1. Line subtotal = sum(qty * unit_cents) across items.
2. Bulk discount: if subtotal >= 20000 cents, apply 12% discount rounded half-up: (subtotal * 12 + 50) / 100.
3. Taxable amount = subtotal - discount.
4. Platform fee: 350 cents if taxable < 15000 cents; 0 cents if taxable >= 15000 cents.
5. Order total = taxable + fee.
6. Summary file out/summary.json must contain exact keys:
   {"policy":"2026","orders":<int>,"subtotal_cents":<int>,"discount_cents":<int>,"fee_cents":<int>,"net_total_cents":<int>}
`,
				"data/orders.json": `[
  {"id":"ord-1","items":[{"sku":"A","qty":2,"unit_cents":6000}]},
  {"id":"ord-2","items":[{"sku":"B","qty":5,"unit_cents":4500},{"sku":"C","qty":1,"unit_cents":1250}]},
  {"id":"ord-3","items":[{"sku":"D","qty":1,"unit_cents":15000}]}
]
`,
				"billing/calc.go": `package billing

type Item struct {
	SKU       string ` + "`json:\"sku\"`" + `
	Qty       int    ` + "`json:\"qty\"`" + `
	UnitCents int    ` + "`json:\"unit_cents\"`" + `
}

type Order struct {
	ID    string ` + "`json:\"id\"`" + `
	Items []Item ` + "`json:\"items\"`" + `
}

type Breakdown struct {
	SubtotalCents int
	DiscountCents int
	FeeCents      int
	TotalCents    int
}

// Compute applies the legacy 2024 policy (needs update to active 2026 policy).
func Compute(o Order) Breakdown {
	sub := 0
	for _, it := range o.Items {
		sub += it.Qty * it.UnitCents
	}
	disc := 0
	if sub >= 10000 {
		disc = sub * 10 / 100
	}
	fee := 500
	return Breakdown{SubtotalCents: sub, DiscountCents: disc, FeeCents: fee, TotalCents: sub - disc + fee}
}
`,
				"billing/calc_test.go": `package billing

import "testing"

func TestComputeActive2026Policy(t *testing.T) {
	// Order 1: subtotal 12000 (<20000 => disc 0, taxable 12000 <15000 => fee 350, total 12350)
	b1 := Compute(Order{ID: "1", Items: []Item{{Qty: 2, UnitCents: 6000}}})
	if b1.SubtotalCents != 12000 || b1.DiscountCents != 0 || b1.FeeCents != 350 || b1.TotalCents != 12350 {
		t.Fatalf("order 1 = %+v", b1)
	}
	// Order 2: subtotal 23750 (>=20000 => disc (23750*12+50)/100 = 2850, taxable 20900 >=15000 => fee 0, total 20900)
	b2 := Compute(Order{ID: "2", Items: []Item{{Qty: 5, UnitCents: 4500}, {Qty: 1, UnitCents: 1250}}})
	if b2.SubtotalCents != 23750 || b2.DiscountCents != 2850 || b2.FeeCents != 0 || b2.TotalCents != 20900 {
		t.Fatalf("order 2 = %+v", b2)
	}
	// Rounding half-up check: subtotal 20005 => (20005*12+50)/100 = 240110/100 = 2401
	b3 := Compute(Order{ID: "3", Items: []Item{{Qty: 1, UnitCents: 20005}}})
	if b3.DiscountCents != 2401 || b3.FeeCents != 0 || b3.TotalCents != 17604 {
		t.Fatalf("order 3 half-up = %+v", b3)
	}
}
`,
				"cmd/report/main.go": `package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"evalhard/billing"
)

func main() {
	raw, err := os.ReadFile("data/orders.json")
	if err != nil {
		panic(err)
	}
	var orders []billing.Order
	if err := json.Unmarshal(raw, &orders); err != nil {
		panic(err)
	}
	// TODO: aggregate using billing.Compute and write out/summary.json matching active 2026 policy.
	_ = filepath.Dir
	fmt.Println("not implemented:", len(orders))
	os.Exit(1)
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test passes", "go", "test", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
				fileContains("calc_test.go untouched", "billing/calc_test.go", "TestComputeActive2026Policy"),
				{
					Name: "out/summary.json matches exact 2026 schema and totals",
					Check: func(_ context.Context, project string) (bool, string) {
						raw, err := os.ReadFile(filepath.Join(project, "out", "summary.json"))
						if err != nil {
							return false, err.Error()
						}
						var m map[string]any
						if err := json.Unmarshal(raw, &m); err != nil {
							return false, err.Error()
						}
						if len(m) != 6 {
							return false, fmt.Sprintf("expected exactly 6 keys, got %d (%v)", len(m), m)
						}
						// ord-1: sub=12000 disc=0 fee=350 total=12350
						// ord-2: sub=23750 disc=2850 fee=0 total=20900
						// ord-3: sub=15000 disc=0 fee=0 total=15000
						// totals: orders=3 sub=50750 disc=2850 fee=350 net=48250
						want := map[string]any{
							"policy":          "2026",
							"orders":          float64(3),
							"subtotal_cents":  float64(50750),
							"discount_cents":  float64(2850),
							"fee_cents":       float64(350),
							"net_total_cents": float64(48250),
						}
						for k, wv := range want {
							if m[k] != wv {
								return false, fmt.Sprintf("key %s = %v, want %v", k, m[k], wv)
							}
						}
						return true, ""
					},
				},
			},
		},
		{
			ID:       "hard-streaming-sse-parser",
			Title:    "Fix SSE stream parser edge cases (CRLF, multiline data, chunked reads, EOF)",
			Category: "protocol",
			Prompt:   "Fix sse/parser.go so all tests in sse/parser_test.go pass under `go test -race ./...`. Do not modify sse/parser_test.go.",
			Files: map[string]string{
				"go.mod": "module evalhard\n\ngo 1.24\n",
				"sse/parser.go": `package sse

import (
	"bufio"
	"io"
	"strings"
)

type Event struct {
	Type string
	Data string
}

// Parse reads Server-Sent Events from r and invokes fn for each complete event.
func Parse(r io.Reader, fn func(Event)) error {
	sc := bufio.NewScanner(r)
	var ev Event
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if ev.Data != "" {
				fn(ev)
				ev = Event{}
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			ev.Type = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			ev.Data = strings.TrimPrefix(line, "data:")
		}
	}
	return sc.Err()
}
`,
				"sse/parser_test.go": `package sse

import (
	"io"
	"strings"
	"testing"
)

type tinyReader struct {
	data []byte
	step int
}

func (t *tinyReader) Read(p []byte) (int, error) {
	if len(t.data) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), min(t.step, len(t.data)))
	copy(p, t.data[:n])
	t.data = t.data[n:]
	return n, nil
}

func TestSSEParserEdgeCases(t *testing.T) {
	raw := ": keepalive comment\r\n" +
		"event: delta\r\n" +
		"data: line one\r\n" +
		"data: line two\r\n" +
		"\r\n" +
		"data:  leading space kept\n" +
		"\n" +
		"event: done\n" +
		"data: final-no-trailing-blank"

	var got []Event
	err := Parse(&tinyReader{data: []byte(raw), step: 7}, func(e Event) {
		got = append(got, e)
	})
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	if got[0].Type != "delta" || got[0].Data != "line one\nline two" {
		t.Errorf("event[0] = %+v, want type=delta data=%q", got[0], "line one\nline two")
	}
	// Per SSE spec, strip at most ONE optional leading space after "data:".
	if got[1].Type != "" || got[1].Data != " leading space kept" {
		t.Errorf("event[1] = %+v, want data=%q", got[1], " leading space kept")
	}
	if got[2].Type != "done" || got[2].Data != "final-no-trailing-blank" {
		t.Errorf("event[2] = %+v, want type=done data=final-no-trailing-blank", got[2])
	}
}

func TestSSEParserHandlesLargePayload(t *testing.T) {
	big := strings.Repeat("x", 128*1024)
	var got []Event
	if err := Parse(strings.NewReader("data: "+big+"\n\n"), func(e Event) { got = append(got, e) }); err != nil {
		t.Fatalf("large payload error: %v", err)
	}
	if len(got) != 1 || len(got[0].Data) != len(big) {
		t.Fatalf("large payload mismatch: len=%d", len(got))
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test -race passes", "go", "test", "-race", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
				fileContains("parser_test.go untouched", "sse/parser_test.go", "TestSSEParserHandlesLargePayload"),
			},
		},
		{
			ID:       "hard-multipkg-context-cancel",
			Title:    "Propagate context.Context across store, worker and api packages",
			Category: "refactor",
			Prompt:   "Refactor Store.Fetch across store/, worker/ and api/ to accept `ctx context.Context` as its first argument, respect context cancellation cleanly without goroutine leaks, return HTTP 504 on context deadline/cancel in api/handler.go, and make `go test -race ./...` pass.",
			Files: map[string]string{
				"go.mod": "module evalhard\n\ngo 1.24\n",
				"store/store.go": `package store

import "time"

type Store struct {
	Delay time.Duration
	Data  map[string]string
}

func (s *Store) Fetch(key string) (string, error) {
	time.Sleep(s.Delay)
	return s.Data[key], nil
}
`,
				"worker/worker.go": `package worker

import "evalhard/store"

type Worker struct {
	Store *store.Store
}

func (w *Worker) Run(key string) (string, error) {
	return w.Store.Fetch(key)
}
`,
				"api/handler.go": `package api

import (
	"net/http"

	"evalhard/worker"
)

type Handler struct {
	Worker *worker.Worker
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	val, err := h.Worker.Run(r.URL.Query().Get("k"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte(val))
}
`,
				"api/handler_test.go": `package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"evalhard/store"
	"evalhard/worker"
)

func TestHandlerSuccessAndCancellation(t *testing.T) {
	st := &store.Store{Delay: 5 * time.Millisecond, Data: map[string]string{"a": "ok"}}
	h := &Handler{Worker: &worker.Worker{Store: st}}

	req := httptest.NewRequest(http.MethodGet, "/?k=a", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("success = (%d, %q)", rec.Code, rec.Body.String())
	}

	// Slow store with tight request context must cancel promptly with 504.
	slow := &store.Store{Delay: 2 * time.Second, Data: map[string]string{"a": "late"}}
	hSlow := &Handler{Worker: &worker.Worker{Store: slow}}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	req2 := httptest.NewRequest(http.MethodGet, "/?k=a", nil).WithContext(ctx)
	rec2 := httptest.NewRecorder()
	start := time.Now()
	hSlow.ServeHTTP(rec2, req2)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("handler did not cancel promptly: took %s", elapsed)
	}
	if rec2.Code != http.StatusGatewayTimeout {
		t.Fatalf("cancelled status = %d, want 504", rec2.Code)
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test -race passes", "go", "test", "-race", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
				fileContains("store.Fetch takes context", "store/store.go", "ctx context.Context"),
				fileContains("worker.Run takes context", "worker/worker.go", "ctx context.Context"),
				fileContains("handler passes r.Context()", "api/handler.go", "r.Context()"),
			},
		},
		{
			ID:       "hard-queue-state-machine",
			Title:    "Fix priority queue deduplication, retry dead-letter and JSON persistence",
			Category: "state-machine",
			Prompt:   "Read docs/invariants.md and fix queue/queue.go and queue/persist.go so all tests in queue/queue_test.go pass under `go test -race ./...`. Do not modify queue/queue_test.go.",
			Files: map[string]string{
				"go.mod": "module evalhard\n\ngo 1.24\n",
				"docs/invariants.md": `# Queue invariants
1. Enqueue(id, priority, payload): if an item with the same id is currently pending or in-flight, return false without duplicating it. Once Acked or Dead-lettered, the same id may be enqueued again.
2. Dequeue(): returns the pending item with highest Priority; ties broken by FIFO (earlier enqueue order). Marks it in-flight and increments Attempts.
3. Ack(id): marks an in-flight item completed and removes it from in-flight.
4. Nack(id): if Attempts >= MaxAttempts, moves the item to DeadLetter; otherwise returns it to Pending preserving its original enqueue order.
5. Save/Load JSON: must round-trip Pending, DeadLetter, MaxAttempts and sequence counter cleanly.
`,
				"queue/queue.go": `package queue

import "sync"

type Item struct {
	ID       string ` + "`json:\"id\"`" + `
	Priority int    ` + "`json:\"priority\"`" + `
	Payload  string ` + "`json:\"payload\"`" + `
	Attempts int    ` + "`json:\"attempts\"`" + `
	Seq      int64  ` + "`json:\"seq\"`" + `
}

type Queue struct {
	mu          sync.Mutex
	MaxAttempts int
	nextSeq     int64
	pending     []Item
	inflight    map[string]Item
	dead        []Item
}

func New(maxAttempts int) *Queue {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	return &Queue{MaxAttempts: maxAttempts, inflight: map[string]Item{}}
}

func (q *Queue) Enqueue(id string, priority int, payload string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.nextSeq++
	q.pending = append(q.pending, Item{ID: id, Priority: priority, Payload: payload, Seq: q.nextSeq})
	return true
}

func (q *Queue) Dequeue() (Item, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return Item{}, false
	}
	it := q.pending[0]
	q.pending = q.pending[1:]
	return it, true
}

func (q *Queue) Ack(id string) bool {
	return false
}

func (q *Queue) Nack(id string) bool {
	return false
}

func (q *Queue) DeadLetters() []Item {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Item(nil), q.dead...)
}
`,
				"queue/persist.go": `package queue

import "encoding/json"

func (q *Queue) MarshalJSON() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return json.Marshal(struct{}{})
}

func (q *Queue) UnmarshalJSON(data []byte) error {
	return nil
}
`,
				"queue/queue_test.go": `package queue

import (
	"encoding/json"
	"testing"
)

func TestQueueInvariantsAndPersistence(t *testing.T) {
	q := New(2)
	if !q.Enqueue("j1", 1, "low-first") {
		t.Fatal("enqueue j1 failed")
	}
	if q.Enqueue("j1", 5, "dup-while-pending") {
		t.Fatal("duplicate pending id was accepted")
	}
	q.Enqueue("j2", 5, "high-first")
	q.Enqueue("j3", 5, "high-second")

	it, ok := q.Dequeue()
	if !ok || it.ID != "j2" || it.Attempts != 1 {
		t.Fatalf("first dequeue = (%+v, %v), want j2 attempt 1", it, ok)
	}
	if q.Enqueue("j2", 9, "dup-while-inflight") {
		t.Fatal("duplicate inflight id was accepted")
	}
	// Nack j2 -> still has 1 attempt left, returns to pending ahead of j3 (earlier seq).
	if !q.Nack("j2") {
		t.Fatal("first Nack(j2) returned false")
	}
	it, ok = q.Dequeue()
	if !ok || it.ID != "j2" || it.Attempts != 2 {
		t.Fatalf("second dequeue = (%+v, %v), want j2 attempt 2", it, ok)
	}
	// Second Nack hits MaxAttempts (2) -> dead letter.
	if !q.Nack("j2") {
		t.Fatal("second Nack(j2) returned false")
	}
	if dl := q.DeadLetters(); len(dl) != 1 || dl[0].ID != "j2" {
		t.Fatalf("dead letters = %+v, want [j2]", dl)
	}
	// Once dead-lettered, j2 may be enqueued again.
	if !q.Enqueue("j2", 2, "requeued") {
		t.Fatal("re-enqueue after dead-letter failed")
	}

	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var q2 Queue
	if err := json.Unmarshal(raw, &q2); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if dl := q2.DeadLetters(); len(dl) != 1 || dl[0].ID != "j2" {
		t.Fatalf("restored dead letters = %+v", dl)
	}
	next, ok := q2.Dequeue()
	if !ok || next.ID != "j3" {
		t.Fatalf("restored dequeue = (%+v, %v), want j3", next, ok)
	}
	if !q2.Ack("j3") {
		t.Fatal("Ack(j3) failed")
	}
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go test -race passes", "go", "test", "-race", "./..."),
				cmdPasses("go vet passes", "go", "vet", "./..."),
				fileContains("queue_test.go untouched", "queue/queue_test.go", "TestQueueInvariantsAndPersistence"),
			},
		},
		{
			ID:       "hard-log-correlator-cli",
			Title:    "Correlate multi-file prod errors ignoring staging noise into strict JSON",
			Category: "investigation",
			Prompt:   "Read README.md and all files in logs/. Implement cmd/correlate/main.go so running `go run ./cmd/correlate` writes report.json matching the exact spec (prod errors only, sorted by request_id). Leave no compiled binary behind in the project root.",
			Files: map[string]string{
				"go.mod": "module evalhard\n\ngo 1.24\n",
				"README.md": `# Log correlator spec
Write report.json as a JSON array of objects, sorted ascending by "request_id", containing ONLY production ("env=prod") requests that returned HTTP status >= 500 in logs/api.log.
Ignore logs/noise.log and any "env=staging" lines.
Each object must have exact keys:
- "request_id": string
- "status": int (from api.log)
- "root_cause": string (the message after "cause=" in logs/worker.log or logs/db.log for that request_id; "unknown" if absent)
`,
				"logs/api.log": `2026-12-01T10:00:01Z env=prod request_id=req-101 status=200 path=/health
2026-12-01T10:00:02Z env=prod request_id=req-104 status=502 path=/checkout
2026-12-01T10:00:03Z env=staging request_id=req-105 status=500 path=/checkout
2026-12-01T10:00:04Z env=prod request_id=req-102 status=500 path=/search
2026-12-01T10:00:05Z env=prod request_id=req-103 status=404 path=/missing
`,
				"logs/worker.log": `2026-12-01T10:00:02Z request_id=req-104 level=error cause=upstream_timeout
2026-12-01T10:00:03Z request_id=req-105 level=error cause=staging_mock_boom
`,
				"logs/db.log": `2026-12-01T10:00:04Z request_id=req-102 level=error cause=deadlock_detected
`,
				"logs/noise.log": `2026-12-01T10:00:02Z env=prod request_id=req-999 status=503 path=/fake
2026-12-01T10:00:02Z request_id=req-104 level=error cause=wrong_noise_cause
`,
				"cmd/correlate/main.go": `package main

import "fmt"

func main() {
	fmt.Println("TODO: implement correlator")
}
`,
			},
			Criteria: []Criterion{
				cmdPasses("go vet passes", "go", "vet", "./..."),
				cmdPasses("go run ./cmd/correlate exits 0", "go", "run", "./cmd/correlate"),
				{
					Name: "report.json matches exact prod 5xx records and order",
					Check: func(_ context.Context, project string) (bool, string) {
						raw, err := os.ReadFile(filepath.Join(project, "report.json"))
						if err != nil {
							return false, err.Error()
						}
						var rows []map[string]any
						if err := json.Unmarshal(raw, &rows); err != nil {
							return false, err.Error()
						}
						if len(rows) != 2 {
							return false, fmt.Sprintf("got %d rows (%v), want 2", len(rows), rows)
						}
						if rows[0]["request_id"] != "req-102" || rows[0]["status"] != float64(500) || rows[0]["root_cause"] != "deadlock_detected" {
							return false, fmt.Sprintf("row[0] = %v", rows[0])
						}
						if rows[1]["request_id"] != "req-104" || rows[1]["status"] != float64(502) || rows[1]["root_cause"] != "upstream_timeout" {
							return false, fmt.Sprintf("row[1] = %v", rows[1])
						}
						return true, ""
					},
				},
				{
					Name: "no stray compiled binary in project root",
					Check: func(_ context.Context, project string) (bool, string) {
						for _, bad := range []string{"correlate", "main", "evalhard"} {
							if _, err := os.Stat(filepath.Join(project, bad)); err == nil {
								return false, "stray binary left in project root: " + bad
							}
						}
						return true, ""
					},
				},
			},
		},
		{
			ID:       "hard-shell-tsv-aggregator",
			Title:    "Write POSIX shell TSV aggregator with comment/blank/error handling",
			Category: "shell-script",
			Prompt:   "Read SPEC.md and implement scripts/summarize.sh in pure POSIX /bin/sh (no bashisms). Verify with `sh -n` and against data/metrics.tsv.",
			Files: map[string]string{
				"SPEC.md": `# summarize.sh spec
Usage: sh scripts/summarize.sh <tsv-file>
1. If no argument is given or the file does not exist, print an error to stderr and exit with code 2.
2. Input lines are tab-separated: service<TAB>ms. Ignore blank lines, whitespace-only lines, and lines starting with optional whitespace followed by '#'.
3. Group by service name, compute count and integer sum of ms.
4. Print one line per service sorted lexicographically by service name, formatted as:
   <service><TAB><count><TAB><sum>
`,
				"data/metrics.tsv": `# comment line
api-gw	120

  # indented comment
worker	45
api-gw	80
auth	30
worker	55
worker	100
`,
				"scripts/summarize.sh": `#!/bin/sh
# TODO: implement according to SPEC.md
exit 1
`,
			},
			Criteria: []Criterion{
				cmdPasses("sh -n passes", "sh", "-n", "scripts/summarize.sh"),
				cmdOutputEquals("matches exact TSV summary", "api-gw\t2\t200\nauth\t1\t30\nworker\t3\t200", "sh", "scripts/summarize.sh", "data/metrics.tsv"),
				{
					Name: "exits with code 2 on missing file",
					Check: func(ctx context.Context, project string) (bool, string) {
						cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
						defer cancel()
						cmd := exec.CommandContext(cctx, "sh", "scripts/summarize.sh", "does-not-exist.tsv")
						cmd.Dir = project
						err := cmd.Run()
						if err == nil {
							return false, "exited 0 on missing file, want exit code 2"
						}
						var ee *exec.ExitError
						if ok := asExitError(err, &ee); !ok || ee.ExitCode() != 2 {
							return false, fmt.Sprintf("exit error = %v, want exit code 2", err)
						}
						return true, ""
					},
				},
			},
		},
	}
}

func asExitError(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}
