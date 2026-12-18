package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostEditDiagnosticsCatchGoAndJSONSyntaxErrors(t *testing.T) {
	base := t.TempDir()
	r := testRoot(t, base)

	// Valid Go produces no diagnostics.
	raw, _ := json.Marshal(WriteFileArgs{Path: "good.go", Content: "package main\n\nfunc main() {}\n"})
	res, err := r.WriteFile(context.Background(), raw)
	if err != nil {
		t.Fatalf("WriteFile good.go: %v", err)
	}
	if strings.Contains(res.Output, "diagnostics") || res.Meta["diagnostics"] != nil {
		t.Fatalf("valid Go produced diagnostics: %q meta=%v", res.Output, res.Meta)
	}

	// Broken Go returns exact line:col diagnostics in tool output.
	raw, _ = json.Marshal(WriteFileArgs{Path: "bad.go", Content: "package main\n\nfunc main() {\n\tx := (\n}\n"})
	res, err = r.WriteFile(context.Background(), raw)
	if err != nil {
		t.Fatalf("WriteFile bad.go: %v", err)
	}
	if !strings.Contains(res.Output, "diagnostics (") || !strings.Contains(res.Output, "bad.go:") {
		t.Fatalf("broken Go missed diagnostics: %q", res.Output)
	}
	if n, _ := res.Meta["diagnostics"].(int); n < 1 {
		t.Fatalf("expected diagnostics count in meta, got %v", res.Meta)
	}

	// Editing JSON into invalid syntax triggers diagnostics with line/col.
	jsonPath := filepath.Join(base, "cfg.json")
	if err := os.WriteFile(jsonPath, []byte("{\"ok\": true}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = r.ReplaceInFile(context.Background(), json.RawMessage(`{"path":"cfg.json","old_string":"true","new_string":"true,"}`))
	if err != nil {
		t.Fatalf("ReplaceInFile cfg.json: %v", err)
	}
	if !strings.Contains(res.Output, "diagnostics (1 syntax issue in cfg.json):") || !strings.Contains(res.Output, "cfg.json:1:") {
		t.Fatalf("broken JSON missed diagnostics: %q", res.Output)
	}

	// Plain text files incur zero diagnostics.
	raw, _ = json.Marshal(WriteFileArgs{Path: "notes.txt", Content: "{{{ not code"})
	res, err = r.WriteFile(context.Background(), raw)
	if err != nil {
		t.Fatalf("WriteFile notes.txt: %v", err)
	}
	if strings.Contains(res.Output, "diagnostics") {
		t.Fatalf("plain text produced diagnostics: %q", res.Output)
	}
}
