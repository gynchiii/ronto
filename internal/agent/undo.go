package agent

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gynchiii/ronto/internal/config"
	"github.com/gynchiii/ronto/internal/store"
)

const (
	maxUndoTurns     = 20
	maxUndoFileBytes = 16 << 20
)

// ErrNothingToUndo is returned when a session has no saved turn snapshots left
// to revert.
var ErrNothingToUndo = errors.New("Nothing to undo in this session")

// UndoResult reports what one /undo operation changed on disk and how many
// earlier turns remain in the undo stack.
type UndoResult struct {
	Restored  []string `json:"restored"`
	Removed   []string `json:"removed"`
	Remaining int      `json:"remaining"`
}

type undoManifest struct {
	Turns []undoTurn `json:"turns"`
}

type undoTurn struct {
	ID    string     `json:"id"`
	At    time.Time  `json:"at"`
	Files []undoFile `json:"files"`
}

type undoFile struct {
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Mode    os.FileMode `json:"mode,omitempty"`
	Blob    string      `json:"blob,omitempty"`
}

// turnUndo captures the pre-turn state of every file modified by write or edit
// during one turn, storing blobs under the session's ~/.ronto undo directory.
type turnUndo struct {
	dir  string
	id   string
	mu   sync.Mutex
	seen map[string]bool
	list []undoFile
}

func newTurnUndo(dir string) *turnUndo {
	return &turnUndo{
		dir:  dir,
		id:   "turn_" + rand.Text()[:12],
		seen: map[string]bool{},
	}
}

// Record snapshots absPath the first time relPath is modified during the turn.
func (u *turnUndo) Record(relPath, absPath string) {
	if u == nil || u.dir == "" || relPath == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.seen[relPath] {
		return
	}
	u.seen[relPath] = true

	info, err := os.Stat(absPath)
	if errors.Is(err, os.ErrNotExist) {
		u.list = append(u.list, undoFile{Path: relPath, Existed: false})
		return
	}
	if err != nil || info.IsDir() || info.Size() > maxUndoFileBytes {
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		return
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxUndoFileBytes+1))
	_ = f.Close()
	if readErr != nil || len(data) > maxUndoFileBytes {
		return
	}

	turnDir := filepath.Join(u.dir, u.id)
	if err := os.MkdirAll(turnDir, 0o700); err != nil {
		return
	}
	blob := fmt.Sprintf("%03d.blob", len(u.list))
	if err := config.WriteAtomicNoSync(filepath.Join(turnDir, blob), data, 0o600); err != nil {
		return
	}
	u.list = append(u.list, undoFile{
		Path:    relPath,
		Existed: true,
		Mode:    info.Mode().Perm(),
		Blob:    blob,
	})
}

// Commit appends the turn's captured files to the session's undo stack and
// prunes turns past maxUndoTurns.
func (u *turnUndo) Commit() {
	if u == nil || u.dir == "" {
		return
	}
	u.mu.Lock()
	files := append([]undoFile(nil), u.list...)
	u.mu.Unlock()
	if len(files) == 0 {
		return
	}
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return
	}
	m := loadUndoManifest(u.dir)
	m.Turns = append(m.Turns, undoTurn{ID: u.id, At: time.Now().UTC(), Files: files})
	for len(m.Turns) > maxUndoTurns {
		old := m.Turns[0]
		m.Turns = m.Turns[1:]
		_ = os.RemoveAll(filepath.Join(u.dir, old.ID))
	}
	_ = saveUndoManifest(u.dir, m)
}

func undoManifestPath(dir string) string {
	return filepath.Join(dir, "history.json")
}

func loadUndoManifest(dir string) undoManifest {
	raw, err := os.ReadFile(undoManifestPath(dir))
	if err != nil {
		return undoManifest{}
	}
	var m undoManifest
	if json.Unmarshal(raw, &m) != nil {
		return undoManifest{}
	}
	return m
}

func saveUndoManifest(dir string, m undoManifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteAtomicNoSync(undoManifestPath(dir), raw, 0o600)
}

// Undo reverts the files modified in the session's most recent editing turn.
func (e *Engine) Undo(id string) (UndoResult, error) {
	s, err := e.Get(id)
	if err != nil {
		return UndoResult{}, err
	}
	s.mu.Lock()
	if s.state != StateIdle {
		s.mu.Unlock()
		return UndoResult{}, ErrBusy
	}
	project := s.Project
	seen := s.seen
	s.mu.Unlock()

	undoDir := e.store.UndoDir(id)
	m := loadUndoManifest(undoDir)
	if len(m.Turns) == 0 {
		return UndoResult{}, ErrNothingToUndo
	}

	rootReal, err := filepath.EvalSymlinks(project)
	if err != nil {
		return UndoResult{}, fmt.Errorf("Open project %s: %w", project, err)
	}
	rootReal, err = filepath.Abs(rootReal)
	if err != nil {
		return UndoResult{}, fmt.Errorf("Resolve project %s: %w", project, err)
	}

	turn := m.Turns[len(m.Turns)-1]
	turnDir := filepath.Join(undoDir, turn.ID)
	res := UndoResult{
		Restored: []string{},
		Removed:  []string{},
	}

	for _, f := range turn.Files {
		target, ok := safeProjectTarget(rootReal, f.Path)
		if !ok {
			return UndoResult{}, fmt.Errorf("Refused to undo path outside project: %s", f.Path)
		}
		if !f.Existed {
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return UndoResult{}, fmt.Errorf("Remove %s: %w", f.Path, err)
			}
			res.Removed = append(res.Removed, f.Path)
			seen.Forget(target)
			continue
		}
		blobPath := filepath.Join(turnDir, f.Blob)
		data, err := os.ReadFile(blobPath)
		if err != nil {
			return UndoResult{}, fmt.Errorf("Read backup for %s: %w", f.Path, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return UndoResult{}, fmt.Errorf("Create folder for %s: %w", f.Path, err)
		}
		perm := f.Mode
		if perm == 0 {
			perm = 0o644
		}
		if err := config.WriteAtomicNoSync(target, data, perm); err != nil {
			return UndoResult{}, fmt.Errorf("Restore %s: %w", f.Path, err)
		}
		res.Restored = append(res.Restored, f.Path)
		seen.Forget(target)
	}

	m.Turns = m.Turns[:len(m.Turns)-1]
	res.Remaining = len(m.Turns)
	_ = saveUndoManifest(undoDir, m)
	_ = os.RemoveAll(turnDir)

	sort.Strings(res.Restored)
	sort.Strings(res.Removed)

	msg := formatUndoSummary(res)
	s.mu.Lock()
	entry := s.appendEntry(store.Entry{Kind: "status", Content: msg, InContext: false, Visible: true})
	s.mu.Unlock()
	e.save(s)
	e.publish(s.ID, ev("status_entry", map[string]any{"content": entry.Content}))

	return res, nil
}

func safeProjectTarget(rootReal, rel string) (string, bool) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", false
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", false
	}
	target := filepath.Join(rootReal, clean)
	check, err := filepath.Rel(rootReal, target)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}

func formatUndoSummary(r UndoResult) string {
	var parts []string
	if len(r.Restored) > 0 {
		parts = append(parts, fmt.Sprintf("restored %s", strings.Join(r.Restored, ", ")))
	}
	if len(r.Removed) > 0 {
		parts = append(parts, fmt.Sprintf("removed %s", strings.Join(r.Removed, ", ")))
	}
	if len(parts) == 0 {
		return "Reverted last turn"
	}
	return "Reverted last turn: " + strings.Join(parts, "; ")
}
