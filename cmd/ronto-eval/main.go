// Command ronto-eval runs Ronto's deterministic local benchmark suite against
// a model server and records JSONL traces for comparing harness revisions.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gynchiii/ronto/internal/config"
	"github.com/gynchiii/ronto/internal/eval"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Ronto-eval: "+err.Error())
		os.Exit(1)
	}
}

func run(argv []string) error {
	if len(argv) == 0 {
		printUsage()
		return nil
	}
	switch argv[0] {
	case "list":
		return listCmd(argv[1:])
	case "run":
		return runCmd(argv[1:])
	case "compare":
		return compareCmd(argv[1:])
	case "-h", "--help", "help":
		printUsage()
		return nil
	default:
		return fmt.Errorf("Unknown subcommand %q: use list, run or compare", argv[0])
	}
}

func printUsage() {
	fmt.Print(`ronto-eval: Deterministic benchmark and JSONL trace runner for Ronto.

Usage:
  ronto-eval list [-suite default|hard|all]       List benchmark tasks
  ronto-eval run [flags]                          Run tasks against a model server
  ronto-eval compare <base.jsonl> <cand.jsonl>    Compare two trace files
`)
}

func listCmd(argv []string) error {
	var suite string
	fs := flag.NewFlagSet("ronto-eval list", flag.ContinueOnError)
	fs.StringVar(&suite, "suite", "default", "Task suite: default, hard or all")
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	tasks, err := eval.SuiteByName(suite)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		fmt.Printf("%-28s [%-15s] %s (%d criteria)\n", t.ID, t.Category, t.Title, len(t.Criteria))
	}
	return nil
}

func runCmd(argv []string) error {
	var (
		homeDir  string
		url      string
		key      string
		protocol string
		model    string
		effort   string
		suite    string
		taskList string
		outPath  string
		trials   int
		timeoutS int
		maxCalls int
	)
	fs := flag.NewFlagSet("ronto-eval run", flag.ContinueOnError)
	fs.StringVar(&homeDir, "home", os.Getenv("RONTO_HOME"), "Ronto state directory for default agent config, default ~/.ronto")
	fs.StringVar(&url, "url", "", "Model server URL (defaults to active agent in config.json)")
	fs.StringVar(&key, "key", "", "Model server API key (defaults to active agent in config.json)")
	fs.StringVar(&protocol, "protocol", "", "Protocol: llamacpp, chat, responses, basalt (defaults to active agent)")
	fs.StringVar(&model, "model", "", "Model id (defaults to active agent in config.json)")
	fs.StringVar(&effort, "effort", "", "Reasoning effort preset (defaults to active agent)")
	fs.StringVar(&suite, "suite", "default", "Task suite: default, hard or all")
	fs.StringVar(&taskList, "tasks", "", "Comma-separated task ids to run (default all in suite)")
	fs.StringVar(&outPath, "out", "", "JSONL output file (default ~/.ronto/eval/<run-id>.jsonl)")
	fs.IntVar(&trials, "trials", 1, "Number of trials per task")
	fs.IntVar(&timeoutS, "timeout", 180, "Per-task timeout in seconds")
	fs.IntVar(&maxCalls, "max-calls", 30, "Max tool calls per task")
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	// Fill missing connection fields from the user's active Ronto agent.
	var p config.Paths
	var err error
	if homeDir != "" {
		p = config.DiscoverPathsIn(homeDir)
	} else {
		p, err = config.DiscoverPaths()
		if err != nil {
			return err
		}
	}
	if cfgStore, err := config.Open(p); err == nil {
		c := cfgStore.Config()
		if ag, ok := c.Agent(); ok {
			if url == "" {
				url = ag.URL
			}
			if key == "" {
				key = ag.Key
			}
			if protocol == "" {
				protocol = string(ag.Protocol)
			}
			if model == "" {
				model = ag.Model
			}
			if effort == "" {
				effort = string(ag.Effort)
			}
		}
	}
	if url == "" || model == "" {
		return errors.New("Pass -url and -model, or configure an active agent in ~/.ronto/config.json")
	}
	if trials < 1 {
		trials = 1
	}

	tasks, err := eval.SuiteByName(suite)
	if err != nil {
		return err
	}
	if strings.TrimSpace(taskList) != "" {
		want := map[string]bool{}
		for _, id := range strings.Split(taskList, ",") {
			if id = strings.TrimSpace(id); id != "" {
				want[id] = true
			}
		}
		var filtered []eval.Task
		for _, t := range tasks {
			if want[t.ID] {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return fmt.Errorf("No tasks matched %q: run `ronto-eval list` to see valid ids", taskList)
		}
		tasks = filtered
	}

	runID := time.Now().UTC().Format("20060102-150405")
	if outPath == "" {
		outPath = filepath.Join(p.Home, "eval", runID+".jsonl")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return fmt.Errorf("Create trace folder: %w", err)
	}
	outFile, err := os.Create(outPath)
	if err != nil {
		return fmt.Errorf("Create trace file %s: %w", outPath, err)
	}
	defer outFile.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := eval.Config{
		URL:          url,
		Key:          key,
		Protocol:     config.Protocol(protocol),
		Model:        model,
		Effort:       effort,
		Trials:       trials,
		TaskTimeout:  time.Duration(timeoutS) * time.Second,
		MaxToolCalls: maxCalls,
		OutPath:      outPath,
	}

	fmt.Printf("Running %d task(s) x %d trial(s) on %s (%s)\nTrace: %s\n\n", len(tasks), trials, model, url, outPath)
	var all []eval.RunResult
	for _, task := range tasks {
		for trial := 1; trial <= trials; trial++ {
			if ctx.Err() != nil {
				break
			}
			res := eval.RunTask(ctx, cfg, task, runID, trial)
			all = append(all, res)
			if err := eval.WriteJSONL(outFile, res); err != nil {
				return fmt.Errorf("Write trace: %w", err)
			}
			mark := "FAIL"
			if res.AllPassed {
				mark = "PASS"
			}
			fmt.Printf("[%s] %-24s trial=%d criteria=%d/%d tools=%d diag=%d cache=%.0f%% %.1fs\n",
				mark, res.TaskID, res.Trial, res.CriteriaPassed, res.CriteriaTotal,
				res.ToolCalls, res.DiagnosticsCaught, res.CacheHitPct, float64(res.DurationMs)/1000.0)
			if res.Error != "" {
				fmt.Printf("       error: %s\n", res.Error)
			}
		}
	}

	sum := eval.Summarize(all)
	fmt.Printf("\nSummary: all-pass=%.1f%% (%d/%d)  pooled-criteria=%.1f%% (%d/%d)  avg-tools=%.1f  diag=%d  cache=%.1f%%\n",
		sum.AllPassRate, sum.AllPassed, sum.Runs,
		sum.PooledPassRate, sum.CriteriaPassed, sum.CriteriaTotal,
		sum.AvgToolCalls, sum.DiagnosticsCaught, sum.CacheHitPct)
	fmt.Printf("Saved JSONL trace to %s\n", outPath)
	return nil
}

func compareCmd(argv []string) error {
	if len(argv) != 2 {
		return errors.New("Usage: ronto-eval compare <baseline.jsonl> <candidate.jsonl>")
	}
	baseRuns, err := eval.ReadJSONL(argv[0])
	if err != nil {
		return fmt.Errorf("Read baseline %s: %w", argv[0], err)
	}
	candRuns, err := eval.ReadJSONL(argv[1])
	if err != nil {
		return fmt.Errorf("Read candidate %s: %w", argv[1], err)
	}
	fmt.Print(eval.FormatCompare(filepath.Base(argv[0]), eval.Summarize(baseRuns), filepath.Base(argv[1]), eval.Summarize(candRuns)))
	return nil
}
