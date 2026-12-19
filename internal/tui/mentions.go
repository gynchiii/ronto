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

// mentionToken finds an active @file or @/folder mention ending at rune offset
// cursor. Email-like tokens (where @ is preceded by a word character) are ignored.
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
// space when addSpace is true and not already followed by whitespace) and
// returns the updated string and rune cursor position.
func applyMention(input string, start, end int, relPath string, addSpace bool) (string, int) {
	runes := []rune(input)
	start = clamp(start, 0, len(runes))
	end = clamp(end, start, len(runes))
	trail := ""
	if addSpace && (end >= len(runes) || !unicode.IsSpace(runes[end])) {
		trail = " "
	}
	insert := []rune("@" + relPath + trail)
	out := make([]rune, 0, len(runes)-(end-start)+len(insert))
	out = append(out, runes[:start]...)
	out = append(out, insert...)
	out = append(out, runes[end:]...)
	cur := start + len(insert)
	if addSpace && trail == "" && cur < len(out) {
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

// listProjectFiles walks root up to limit entries (both folders with trailing
// "/" and files), skipping VCS and build directories.
func listProjectFiles(root string, limit int) []string {
	if root == "" || limit <= 0 {
		return nil
	}
	var entries []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if skipMentionDir(d.Name()) {
				return filepath.SkipDir
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			entries = append(entries, filepath.ToSlash(rel)+"/")
			if len(entries) >= limit {
				return fs.SkipAll
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		entries = append(entries, filepath.ToSlash(rel))
		if len(entries) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(entries)
	return entries
}

type scoredFile struct {
	path  string
	score int
	depth int
}

// filterFileMentions ranks project folders and files matching query for the
// inline @ popup. A leading "/" (e.g. "@/" or "@/tui") filters folders only.
func filterFileMentions(entries []string, query string, limit int) []slashCmd {
	if len(entries) == 0 || limit <= 0 {
		return nil
	}
	rawQ := strings.ToLower(strings.TrimSpace(query))
	dirsOnly := strings.HasPrefix(rawQ, "/")
	q := strings.TrimLeft(rawQ, "/")

	var hits []scoredFile
	for _, f := range entries {
		isDir := strings.HasSuffix(f, "/")
		if dirsOnly && !isDir {
			continue
		}
		clean := strings.TrimSuffix(f, "/")
		depth := strings.Count(clean, "/")
		if q == "" {
			sc := 1
			if isDir {
				sc = 2
			}
			hits = append(hits, scoredFile{path: f, score: sc, depth: depth})
			continue
		}
		if sc := scoreFileMatch(f, q); sc > 0 {
			hits = append(hits, scoredFile{path: f, score: sc, depth: depth})
		}
	}

	sort.Slice(hits, func(i, j int) bool {
		if q == "" {
			if hits[i].depth != hits[j].depth {
				return hits[i].depth < hits[j].depth
			}
			if hits[i].score != hits[j].score {
				return hits[i].score > hits[j].score
			}
			return hits[i].path < hits[j].path
		}
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].depth != hits[j].depth {
			return hits[i].depth < hits[j].depth
		}
		if !strings.HasSuffix(q, "/") && len(hits[i].path) != len(hits[j].path) {
			return len(hits[i].path) < len(hits[j].path)
		}
		return hits[i].path < hits[j].path
	})

	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]slashCmd, 0, len(hits))
	for _, h := range hits {
		isDir := strings.HasSuffix(h.path, "/")
		clean := strings.TrimSuffix(h.path, "/")
		base := filepath.Base(clean)
		parent := filepath.Dir(clean)
		if parent == "." {
			parent = ""
		}
		if isDir {
			desc := "dir"
			if parent != "" {
				desc = "dir · " + parent
			}
			out = append(out, slashCmd{
				Name: "@" + base + "/",
				Fill: h.path,
				Desc: desc,
			})
			continue
		}
		out = append(out, slashCmd{
			Name: "@" + base,
			Fill: h.path,
			Desc: parent,
		})
	}
	return out
}

func scoreFileMatch(path, q string) int {
	isDir := strings.HasSuffix(path, "/")
	clean := strings.TrimSuffix(path, "/")
	lp := strings.ToLower(path)
	lclean := strings.ToLower(clean)
	base := strings.ToLower(filepath.Base(clean))

	// Drill-down query like "internal/" prioritises direct children inside that folder.
	if strings.HasSuffix(q, "/") {
		if strings.HasPrefix(lp, q) && lp != q {
			rest := strings.TrimPrefix(lp, q)
			restClean := strings.TrimSuffix(rest, "/")
			if !strings.Contains(restClean, "/") {
				if isDir {
					return 95
				}
				return 90
			}
			return 65
		}
		if lp == q {
			return 85
		}
		return 0
	}

	switch {
	case base == q:
		return 100
	case strings.HasPrefix(base, q):
		return 80
	case strings.HasPrefix(lclean, q):
		return 70
	case strings.Contains(base, q):
		return 60
	case strings.Contains(lclean, q):
		return 45
	case fuzzySubseq(lclean, q):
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
