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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	diagMaxLines       = 6
	diagTimeout        = 2 * time.Second
	diagTypeCheckLimit = 3 * time.Second
)

// checkFileDiagnostics runs fast, read-only syntax and lightweight type
// verification for supported extensions immediately after write or edit. It
// never writes files into the project and returns empty output when clean.
func (r *Runner) checkFileDiagnostics(ctx context.Context, relPath, absPath string, content []byte) (string, int) {
	if r.DisableDiagnostics || len(content) == 0 {
		return "", 0
	}
	ext := strings.ToLower(filepath.Ext(relPath))
	kind := "syntax"
	var issues []string
	switch ext {
	case ".go":
		issues = checkGoSyntax(relPath, content)
		if len(issues) == 0 {
			if typeIssues := r.checkGoPackageVet(ctx, relPath, absPath); len(typeIssues) > 0 {
				issues = typeIssues
				kind = "check"
			}
		}
	case ".json":
		issues = checkJSONSyntax(relPath, content)
	case ".sh", ".bash":
		issues = checkShellSyntax(ctx, relPath, absPath)
	case ".py":
		issues = checkPythonSyntax(ctx, relPath, absPath)
	case ".js", ".mjs", ".cjs":
		issues = checkNodeSyntax(ctx, relPath, absPath)
	case ".ts", ".tsx":
		if tsIssues := r.checkTypeScriptFile(ctx, relPath, absPath); len(tsIssues) > 0 {
			issues = tsIssues
			kind = "check"
		}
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
	return fmt.Sprintf("diagnostics (%d %s %s in %s):\n%s", total, kind, noun, relPath, strings.Join(issues, "\n")), total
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

// checkGoPackageVet runs a bounded `go vet` on the edited file's package when
// the file belongs to a Go module inside the project root, catching type errors
// and vet issues without spawning a persistent language server.
func (r *Runner) checkGoPackageVet(ctx context.Context, relPath, absPath string) []string {
	modDir := findUpToRoot(filepath.Dir(absPath), r.Root, "go.mod")
	if modDir == "" {
		return nil
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil
	}
	pkgRel, err := filepath.Rel(modDir, filepath.Dir(absPath))
	if err != nil {
		return nil
	}
	pkgArg := "."
	if pkgRel != "." {
		pkgArg = "./" + filepath.ToSlash(pkgRel)
	}

	cctx, cancel := context.WithTimeout(ctx, diagTypeCheckLimit)
	defer cancel()
	cmd := exec.CommandContext(cctx, goBin, "vet", pkgArg)
	cmd.Dir = modDir
	cmd.Env = append(cmd.Environ(), plainEnv...)
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	if err := cmd.Run(); err == nil || cctx.Err() != nil {
		return nil
	}
	return parseGoVetOutput(combined.String(), modDir, r.Root)
}

func parseGoVetOutput(raw, modDir, root string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "vet: ")
		if !strings.Contains(line, ".go:") {
			continue
		}
		if root != "" && modDir != "" {
			line = strings.ReplaceAll(line, root+string(filepath.Separator), "")
			line = strings.ReplaceAll(line, modDir+string(filepath.Separator), "")
		}
		out = append(out, line)
	}
	return out
}

// checkTypeScriptFile runs a bounded `tsc --noEmit` when tsconfig.json exists
// and filters diagnostics to the edited file.
func (r *Runner) checkTypeScriptFile(ctx context.Context, relPath, absPath string) []string {
	tsDir := findUpToRoot(filepath.Dir(absPath), r.Root, "tsconfig.json")
	if tsDir == "" {
		return nil
	}
	tscBin := filepath.Join(tsDir, "node_modules", ".bin", "tsc")
	if _, err := os.Stat(tscBin); err != nil {
		var lerr error
		tscBin, lerr = exec.LookPath("tsc")
		if lerr != nil {
			return nil
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, tscBin, "--noEmit", "--pretty", "false")
	cmd.Dir = tsDir
	cmd.Env = append(cmd.Environ(), plainEnv...)
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	if err := cmd.Run(); err == nil || cctx.Err() != nil {
		return nil
	}
	relFromTS, _ := filepath.Rel(tsDir, absPath)
	relSlash := filepath.ToSlash(relPath)
	tsSlash := filepath.ToSlash(relFromTS)
	var out []string
	for _, line := range strings.Split(combined.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, tsSlash+"(") || strings.HasPrefix(line, relSlash+"(") || strings.HasPrefix(line, absPath+"(") {
			out = append(out, line)
		}
	}
	return out
}

func findUpToRoot(startDir, rootDir, filename string) string {
	if startDir == "" {
		return ""
	}
	rootClean := ""
	if rootDir != "" {
		rootClean = filepath.Clean(rootDir)
	}
	cur := filepath.Clean(startDir)
	for {
		if info, err := os.Stat(filepath.Join(cur, filename)); err == nil && !info.IsDir() {
			return cur
		}
		if rootClean != "" && cur == rootClean {
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		if rootClean != "" {
			rel, err := filepath.Rel(rootClean, parent)
			if err != nil || strings.HasPrefix(rel, "..") {
				return ""
			}
		}
		cur = parent
	}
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
