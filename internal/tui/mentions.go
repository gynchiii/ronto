package tui

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

const (
	maxMentionFiles   = 4000
	maxMentionResults = 20
)

// mentionToken finds an active @file mention ending at rune offset cursor.
// Email-like tokens (where @ is preceded by a word character) are ignored.
func mentionToken(input string, cursor int) (start, end int, query string, ok bool) {
	runes := []rune(input)
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	if cursor == 0 {
		return 0, 0, "", false
	}

	// Walk back to the beginning of the current non-whitespace token.
	s := cursor
	for s > 0 && !unicode.IsSpace(runes[s-1]) {
		s--
	}
	if s == cursor {
		return 0, 0, "", false
	}
	// Allow leading opening punctuation before @ such as "(@foo" or "\"@foo".
	at := s
	for at < cursor && (runes[at] == '(' || runes[at] == '[' || runes[at] == '"' || runes[at] == '\'' || runes[at] == '`') {
		at++
	}
	if at >= cursor || runes[at] != '@' {
		return 0, 0, "", false
	}
	// Walk forward to include any remaining characters of the same token.
	e := cursor
	for e < len(runes) && !unicode.IsSpace(runes[e]) {
		e++
	}
	return at, e, string(runes[at+1 : cursor]), true
}

// applyMention replaces runes[start:end] with "@relPath" (adding a trailing
// space when not already followed by whitespace) and returns the updated string
// and rune cursor position.
func applyMention(input string, start, end int, relPath string) (string, int) {
	runes := []rune(input)
	start = clamp(start, 0, len(runes))
	end = clamp(end, start, len(runes))
	trail := " "
	if end < len(runes) && unicode.IsSpace(runes[end]) {
		trail = ""
	}
	insert := []rune("@" + relPath + trail)
	out := make([]rune, 0, len(runes)-(end-start)+len(insert))
	out = append(out, runes[:start]...)
	out = append(out, insert...)
	out = append(out, runes[end:]...)
	cur := start + len(insert)
	if trail == "" && cur < len(out) {
		cur++
	}
	return string(out), cur
}

func skipMentionDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "dist", "build", "target", ".next", "__pycache__", ".venv", "venv":
		return true
	}
	return strings.HasPrefix(name, ".") && name != ".github"
}

// listProjectFiles walks root up to limit files, skipping VCS and build dirs.
func listProjectFiles(root string, limit int) []string {
	if root == "" || limit <= 0 {
		return nil
	}
	var files []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipMentionDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(files)
	return files
}

type scoredFile struct {
	path  string
	score int
}

// filterFileMentions ranks project files matching query (exact basename prefix,
// path prefix, substring, or ordered fuzzy subsequence) for the inline popup.
func filterFileMentions(files []string, query string, limit int) []slashCmd {
	if len(files) == 0 || limit <= 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var hits []scoredFile
	for _, f := range files {
		if q == "" {
			hits = append(hits, scoredFile{path: f, score: 1})
			if len(hits) >= limit {
				break
			}
			continue
		}
		if sc := scoreFileMatch(f, q); sc > 0 {
			hits = append(hits, scoredFile{path: f, score: sc})
		}
	}
	if q != "" {
		sort.Slice(hits, func(i, j int) bool {
			if hits[i].score != hits[j].score {
				return hits[i].score > hits[j].score
			}
			if len(hits[i].path) != len(hits[j].path) {
				return len(hits[i].path) < len(hits[j].path)
			}
			return hits[i].path < hits[j].path
		})
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]slashCmd, 0, len(hits))
	for _, h := range hits {
		base := filepath.Base(h.path)
		dir := filepath.Dir(h.path)
		if dir == "." {
			dir = ""
		}
		out = append(out, slashCmd{
			Name: "@" + base,
			Fill: h.path,
			Desc: dir,
		})
	}
	return out
}

func scoreFileMatch(path, q string) int {
	lp := strings.ToLower(path)
	base := strings.ToLower(filepath.Base(path))
	switch {
	case base == q:
		return 100
	case strings.HasPrefix(base, q):
		return 80
	case strings.HasPrefix(lp, q):
		return 70
	case strings.Contains(base, q):
		return 60
	case strings.Contains(lp, q):
		return 45
	case fuzzySubseq(lp, q):
		return 25
	default:
		return 0
	}
}

func fuzzySubseq(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	hi := 0
	for ni := 0; ni < len(needle); ni++ {
		idx := strings.IndexByte(haystack[hi:], needle[ni])
		if idx < 0 {
			return false
		}
		hi += idx + 1
	}
	return true
}
