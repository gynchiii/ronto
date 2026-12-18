package tui

import (
	"os"
	"path/filepath"
	"strings"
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
		{"@/", 2, true, "/", 0, 2},
		{"@/tui", 5, true, "/tui", 0, 5},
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

func TestFilterFileAndFolderMentions(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{
		"ROADMAP.md",
		"docs/tui.md",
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

	entries := listProjectFiles(dir, 100)
	for _, f := range entries {
		if strings.HasPrefix(f, ".git") || strings.HasPrefix(f, "node_modules") {
			t.Fatalf("listProjectFiles leaked ignored path %q", f)
		}
	}

	// "@/" lists folders only, shallowest first.
	dirHits := filterFileMentions(entries, "/", 10)
	if len(dirHits) == 0 {
		t.Fatal("@/ returned no folders")
	}
	for _, h := range dirHits {
		if !strings.HasSuffix(h.Fill, "/") || !strings.HasSuffix(h.Name, "/") {
			t.Fatalf("@/ returned non-folder entry: %+v", h)
		}
	}
	if dirHits[0].Fill != "docs/" || dirHits[1].Fill != "internal/" {
		t.Fatalf("@/ top folders = %+v, want docs/ and internal/ first", dirHits)
	}

	// "@/tui" finds internal/tui/ as a folder with clear dir description.
	tuiDir := filterFileMentions(entries, "/tui", 10)
	if len(tuiDir) != 1 || tuiDir[0].Fill != "internal/tui/" || tuiDir[0].Name != "@tui/" || tuiDir[0].Desc != "dir · internal" {
		t.Fatalf("@/tui = %+v", tuiDir)
	}

	// "@internal/" drills into direct children of internal/.
	drill := filterFileMentions(entries, "internal/", 10)
	if len(drill) < 2 || drill[0].Fill != "internal/tools/" || drill[1].Fill != "internal/tui/" {
		t.Fatalf("@internal/ drill-down = %+v", drill)
	}

	// Regular "@" search finds both files and folders; basename prefix ranks first.
	hits := filterFileMentions(entries, "bor", 10)
	if len(hits) == 0 || hits[0].Fill != "internal/tui/border.go" || hits[0].Name != "@border.go" || hits[0].Desc != "internal/tui" {
		t.Fatalf("hits for 'bor' = %+v", hits)
	}

	// Ordered fuzzy subsequence works too.
	hits = filterFileMentions(entries, "itf", 10)
	if len(hits) == 0 || hits[0].Fill != "internal/tools/fetch.go" {
		t.Fatalf("fuzzy hits for 'itf' = %+v", hits)
	}

	// Applying mention replaces only the @token without doubling trailing space.
	out, cur := applyMention("fix @bor now", 4, 8, "internal/tui/border.go", true)
	if out != "fix @internal/tui/border.go now" || cur != 28 {
		t.Fatalf("applyMention(addSpace=true) = (%q, %d)", out, cur)
	}
	out2, cur2 := applyMention("check @/int", 6, 11, "internal/", false)
	if out2 != "check @internal/" || cur2 != 16 {
		t.Fatalf("applyMention(addSpace=false) = (%q, %d)", out2, cur2)
	}
}

func TestAppAtMentionEnterAndTabOnFolderAndFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal/tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal/tui/border.go"), []byte("package tui\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Tab on a folder drills into it without trailing space so popup stays open.
	a := &app{
		project:          dir,
		editing:          true,
		input:            "inspect @/tui",
		cursor:           13,
		selAnchor:        -1,
		chatSelAnchorRow: -1,
		dirty:            make(chan struct{}, 1),
	}
	menu := a.slashMenu()
	if menu == nil || !menu.IsMention || len(menu.Items) == 0 || menu.Items[0].Fill != "internal/tui/" {
		t.Fatalf("expected @/tui folder menu, got %+v", menu)
	}
	if quit, err := a.edit(key{Name: "tab"}); quit || err != nil {
		t.Fatalf("tab on @/tui returned (%v, %v)", quit, err)
	}
	if a.input != "inspect @internal/tui/" {
		t.Fatalf("input after tab on folder = %q, want drill-down without space", a.input)
	}
	// Popup now shows border.go inside internal/tui/!
	nextMenu := a.slashMenu()
	if nextMenu == nil || len(nextMenu.Items) == 0 || nextMenu.Items[0].Fill != "internal/tui/border.go" {
		t.Fatalf("expected drill-down into internal/tui/border.go, got %+v", nextMenu)
	}

	// Enter on a folder finishes the folder reference with a trailing space.
	a.input = "inspect @/tui"
	a.cursor = 13
	if quit, err := a.edit(key{Name: "enter"}); quit || err != nil {
		t.Fatalf("enter on @/tui returned (%v, %v)", quit, err)
	}
	if a.input != "inspect @internal/tui/ " {
		t.Fatalf("input after enter on folder = %q", a.input)
	}
}
