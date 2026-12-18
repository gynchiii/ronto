package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	diagMaxLines = 6
	diagTimeout  = 2 * time.Second
)

// checkFileDiagnostics runs fast, read-only syntax verification for supported
// file extensions immediately after write or edit. It never writes files into
// the project and returns an empty string when the file parses cleanly or has
// an unsupported extension.
func (r *Runner) checkFileDiagnostics(ctx context.Context, relPath, absPath string, content []byte) (string, int) {
	if r.DisableDiagnostics || len(content) == 0 {
		return "", 0
	}
	ext := strings.ToLower(filepath.Ext(relPath))
	var issues []string
	switch ext {
	case ".go":
		issues = checkGoSyntax(relPath, content)
	case ".json":
		issues = checkJSONSyntax(relPath, content)
	case ".sh", ".bash":
		issues = checkShellSyntax(ctx, relPath, absPath)
	case ".py":
		issues = checkPythonSyntax(ctx, relPath, absPath)
	case ".js", ".mjs", ".cjs":
		issues = checkNodeSyntax(ctx, relPath, absPath)
	default:
		return "", 0
	}
	if len(issues) == 0 {
		return "", 0
	}
	total := len(issues)
	if len(issues) > diagMaxLines {
		issues = append(issues[:diagMaxLines], fmt.Sprintf("... and %d more", total-diagMaxLines))
	}
	noun := "issues"
	if total == 1 {
		noun = "issue"
	}
	return fmt.Sprintf("diagnostics (%d syntax %s in %s):\n%s", total, noun, relPath, strings.Join(issues, "\n")), total
}

func checkGoSyntax(relPath string, src []byte) []string {
	fset := token.NewFileSet()
	_, err := parser.ParseFile(fset, relPath, src, parser.AllErrors)
	if err == nil {
		return nil
	}
	var list scanner.ErrorList
	if errors.As(err, &list) {
		out := make([]string, 0, len(list))
		for _, e := range list {
			out = append(out, e.Error())
		}
		return out
	}
	return []string{err.Error()}
}

func checkJSONSyntax(relPath string, src []byte) []string {
	var v any
	err := json.Unmarshal(src, &v)
	if err == nil {
		return nil
	}
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		line, col := byteOffsetLineCol(src, int(syn.Offset))
		return []string{fmt.Sprintf("%s:%d:%d: %s", relPath, line, col, syn.Error())}
	}
	return []string{fmt.Sprintf("%s: %s", relPath, err.Error())}
}

func byteOffsetLineCol(src []byte, offset int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	line := 1 + bytes.Count(src[:offset], []byte{'\n'})
	lastNL := bytes.LastIndexByte(src[:offset], '\n')
	col := offset - lastNL
	return line, col
}

func checkShellSyntax(ctx context.Context, relPath, absPath string) []string {
	sh, err := exec.LookPath("sh")
	if err != nil {
		return nil
	}
	return runSyntaxCommand(ctx, relPath, absPath, sh, "-n", absPath)
}

func checkPythonSyntax(ctx context.Context, relPath, absPath string) []string {
	py, err := exec.LookPath("python3")
	if err != nil {
		return nil
	}
	// -B prevents Python from writing __pycache__ bytecode into the project.
	return runSyntaxCommand(ctx, relPath, absPath, py, "-B", "-c",
		"import ast, sys; ast.parse(open(sys.argv[1], encoding='utf-8').read(), sys.argv[1])", absPath)
}

func checkNodeSyntax(ctx context.Context, relPath, absPath string) []string {
	node, err := exec.LookPath("node")
	if err != nil {
		return nil
	}
	return runSyntaxCommand(ctx, relPath, absPath, node, "--check", absPath)
}

func runSyntaxCommand(ctx context.Context, relPath, absPath, bin string, args ...string) []string {
	cctx, cancel := context.WithTimeout(ctx, diagTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Env = append(cmd.Environ(), plainEnv...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		return nil
	}
	if cctx.Err() != nil {
		return nil
	}
	raw := strings.TrimSpace(stderr.String())
	if raw == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, absPath, relPath)
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
