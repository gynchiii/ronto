# Ronto benchmarks

Head-to-head measurements of Ronto against OpenCode on identical local models, hardware, workspaces, and deterministic grading rubrics. Every number below was measured directly from live runs recorded as JSONL traces.

## Environment

- Date: 2026-12-19
- Host: macOS arm64 (local client) talking to a self-hosted local inference gateway over loopback
- Primary model: `deepseek-v4.1-flash` (local DeepSeek-V4.1-Flash abliterated, UD-IQ2_XXS)
- Secondary constrained model: `qwen3.8-flash-next` (local Qwen3.8-Flash-Next, IQ3_XXS)
- Harnesses compared:
  - Ronto `v0.4.2` (`CGO_ENABLED=0` static Go binary, 2 direct module dependencies)
  - OpenCode `v2.6.3` (`opencode run --auto --archived --format json`)
- Suite: `ronto-eval -suite hard` (6 multi-file tasks, 22 deterministic criteria: unit tests, `-race` detector, `go vet`, exact JSON schemas, distractor rejection, POSIX `sh -n` and exit-code checks)

## Footprint and cold start

Measured locally on the same machine (`version` averaged over 5 runs; RSS from active background daemon/process):

| Metric | OpenCode `v2.6.3` | Ronto `v0.4.2` | Ratio |
|---|---:|---:|---:|
| Binary size | 222 MB | 12 MB | 18.5x smaller |
| Cold CLI startup (`version`) | 49.2 ms | 7.3 ms | 6.7x faster |
| Resident memory (RSS) | 192 to 248 MB | 24.2 MB | ~9x lower |
| First-turn prompt overhead (`"OK"` probe) | 12,121 tok | ~2,600 tok | ~4.6x smaller |

## Head-to-head on `HardSuite` (`deepseek-v4.1-flash`)

Both harnesses ran sequentially (no GPU contention) on isolated temporary copies of the same 6 tasks and were graded by the same Go criterion functions.

| Metric | OpenCode `v2.6.3` | Ronto `v0.4.2` | Delta |
|---|---:|---:|---:|
| All-pass rate | 6/6 (100.0%) | 6/6 (100.0%) | 0.0% |
| Pooled criterion pass rate | 22/22 (100.0%) | 22/22 (100.0%) | 0.0% |
| Total wall time (6 tasks) | 340.8 s | 304.8 s | -36.0 s (-10.6%) |
| Mean wall time per task | 56.8 s | 50.8 s | -6.0 s |
| Total prompt tokens sent | 419,392 tok | 183,055 tok | -56.4% (2.3x fewer) |
| Uncached prefill tokens | 82,696 tok | 8,300 tok | 10.0x fewer prefill tokens |
| KV cache hit rate | 80.3% | 95.5% | +15.2 pp |
| Total completion tokens | 11,861 tok | 12,343 tok | +482 tok |
| Total tool calls (mean) | 51 (8.5) | 59 (9.8) | +1.3 calls/task |

### Per-task breakdown (`deepseek-v4.1-flash`)

| Task | Criteria | OpenCode time / prompt / cache | Ronto time / prompt / cache |
|---|---:|---|---|
| `hard-distractor-invoice` | 4/4 | 61.9s / 87,833 tok / 83.1% | 41.3s / 29,649 tok / 93.4% |
| `hard-streaming-sse-parser` | 3/3 | 58.8s / 69,327 tok / 80.4% | 66.9s / 30,800 tok / 95.5% |
| `hard-multipkg-context-cancel` | 5/5 | 49.7s / 67,843 tok / 80.0% | 38.6s / 27,229 tok / 95.6% |
| `hard-queue-state-machine` | 3/3 | 60.1s / 58,572 tok / 75.8% | 52.3s / 33,151 tok / 93.7% |
| `hard-log-correlator-cli` | 4/4 | 58.9s / 69,563 tok / 80.4% | 36.1s / 26,744 tok / 95.7% |
| `hard-shell-tsv-aggregator` | 3/3 | 51.5s / 66,254 tok / 80.6% | 69.6s / 35,482 tok / 98.6% |

## Constrained local model (`qwen3.8-flash-next`, IQ3_XXS)

Ronto also ran the same `HardSuite` against a heavily quantized local model (`qwen3.8-flash-next` at `IQ3_XXS`):

| Metric | `deepseek-v4.1-flash` | `qwen3.8-flash-next` (`IQ3_XXS`) |
|---|---:|---:|
| All-pass / pooled criteria | 6/6 (100%) / 22/22 | 6/6 (100%) / 22/22 |
| Runs using `edit`/`write` | 6/6 | 6/6 |
| KV cache hit rate | 95.5% | 97.7% |
| Mean tool calls per task | 9.8 | 14.5 |
| Mean wall time per task | 50.8 s | 98.6 s |

## Tradeoffs observed

- **Where Ronto leads**: context efficiency (-56.4% prompt tokens), prefill cost (10x fewer uncached tokens), KV cache stability (95.5% to 97.7% hit rate), wall time (-10.6%), memory footprint (~9x lower RSS), and binary size (18.5x smaller). On local models with 32K to 64K context windows, halving prompt overhead directly doubles usable session length before compaction.
- **Where OpenCode leads**: fewer shell round-trips on multi-step verification commands (OpenCode allows chaining commands in one `shell` call while Ronto's prompt asks for one command per `bash` call to keep prefix allowlists auditable), plus broader cloud-provider and editor ecosystem integrations.

## Reproduce

```sh
make build-eval
./ronto-eval list -suite all
./ronto-eval run -suite hard -out ~/.ronto/eval/baseline.jsonl
./ronto-eval compare ~/.ronto/eval/baseline.jsonl ~/.ronto/eval/candidate.jsonl
```
