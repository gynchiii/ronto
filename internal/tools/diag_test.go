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

func TestPostEditDiagnosticsCatchGoTypeErrorsViaVet(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "go.mod"), []byte("module diagtest\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := testRoot(t, base)

	// Syntactically valid Go with a real type error (calling a map like a function).
	badType := `package main

func main() {
	causes := map[string]string{"a": "b"}
	_ = causes("a")
}
`
	raw, _ := json.Marshal(WriteFileArgs{Path: "main.go", Content: badType})
	res, err := r.WriteFile(context.Background(), raw)
	if err != nil {
		t.Fatalf("WriteFile main.go: %v", err)
	}
	if !strings.Contains(res.Output, "diagnostics (") || !strings.Contains(res.Output, "cannot call") || !strings.Contains(res.Output, "causes") {
		t.Fatalf("expected go vet type diagnostic, got: %q", res.Output)
	}
	if n, _ := res.Meta["diagnostics"].(int); n < 1 {
		t.Fatalf("expected diagnostics count in meta, got %v", res.Meta)
	}

	// Fixing the type error clears diagnostics completely.
	fixed := `package main

func main() {
	causes := map[string]string{"a": "b"}
	_ = causes["a"]
}
`
	raw, _ = json.Marshal(WriteFileArgs{Path: "main.go", Content: fixed})
	res, err = r.WriteFile(context.Background(), raw)
	if err != nil {
		t.Fatalf("WriteFile fixed main.go: %v", err)
	}
	if strings.Contains(res.Output, "diagnostics") {
		t.Fatalf("valid Go module produced diagnostics: %q", res.Output)
	}
}
