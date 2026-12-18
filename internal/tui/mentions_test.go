package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMentionTokenDetection(t *testing.T) {
	cases := []struct {
		input  string
		cursor int
		wantOK bool
		query  string
		start  int
		end    int
	}{
		{"@bor", 4, true, "bor", 0, 4},
		{"refactor @internal/tui/b", 24, true, "internal/tui/b", 9, 24},
		{"check (@ROAD", 12, true, "ROAD", 7, 12},
		{"email foo@bar.com", 17, false, "", 0, 0},
		{"hello @", 7, true, "", 6, 7},
		{"hello @foo ", 11, false, "", 0, 0},
		{"line1\n@main", 11, true, "main", 6, 11},
	}
	for _, tc := range cases {
		s, e, q, ok := mentionToken(tc.input, tc.cursor)
		if ok != tc.wantOK || q != tc.query || s != tc.start || e != tc.end {
			t.Errorf("mentionToken(%q, %d) = (%d,%d,%q,%v), want (%d,%d,%q,%v)",
				tc.input, tc.cursor, s, e, q, ok, tc.start, tc.end, tc.query, tc.wantOK)
		}
	}
}

func TestFilterFileMentionsAndApply(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{
		"ROADMAP.md",
		"internal/tui/border.go",
		"internal/tui/mentions.go",
		"internal/tools/fetch.go",
		".git/config",
		"node_modules/pkg/index.js",
	} {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files := listProjectFiles(dir, 100)
	for _, f := range files {
		if f == ".git/config" || f == "node_modules/pkg/index.js" {
			t.Fatalf("listProjectFiles leaked ignored path %q", f)
		}
	}

	// Basename prefix ranks first.
	hits := filterFileMentions(files, "bor", 10)
	if len(hits) == 0 || hits[0].Fill != "internal/tui/border.go" || hits[0].Name != "@border.go" || hits[0].Desc != "internal/tui" {
		t.Fatalf("hits for 'bor' = %+v", hits)
	}

	// Ordered fuzzy subsequence works too.
	hits = filterFileMentions(files, "itf", 10)
	if len(hits) == 0 || hits[0].Fill != "internal/tools/fetch.go" {
		t.Fatalf("fuzzy hits for 'itf' = %+v", hits)
	}

	// Applying mention replaces only the @token without doubling trailing space.
	out, cur := applyMention("fix @bor now", 4, 8, "internal/tui/border.go")
	if out != "fix @internal/tui/border.go now" || cur != 28 {
		t.Fatalf("applyMention = (%q, %d)", out, cur)
	}
}

func TestAppAtMentionEnterCompletesWithoutSending(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal/tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal/tui/border.go"), []byte("package tui\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &app{
		project:          dir,
		editing:          true,
		input:            "check @bor",
		cursor:           10,
		selAnchor:        -1,
		chatSelAnchorRow: -1,
		dirty:            make(chan struct{}, 1),
	}
	menu := a.slashMenu()
	if menu == nil || !menu.IsMention || len(menu.Items) == 0 {
		t.Fatalf("expected @file mention menu, got %+v", menu)
	}
	if quit, err := a.edit(key{Name: "enter"}); quit || err != nil {
		t.Fatalf("enter on @mention returned (%v, %v)", quit, err)
	}
	if a.input != "check @internal/tui/border.go " {
		t.Fatalf("input after enter = %q", a.input)
	}
}
