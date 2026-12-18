package agent

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestUndoRevertsMultipleTurnsAndDeletesCreatedFiles(t *testing.T) {
	h := newHarness(t)
	s := h.session(t)

	beforeEntries, err := os.ReadDir(h.project)
	if err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(h.project, "main.go")
	if err := os.WriteFile(existing, []byte("package main\n// v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(h.project, "new.txt")

	// Turn 1: edits main.go twice and creates new.txt.
	u1 := newTurnUndo(h.engine.store.UndoDir(s.ID))
	u1.Record("main.go", existing)
	if err := os.WriteFile(existing, []byte("package main\n// v1a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u1.Record("main.go", existing)
	if err := os.WriteFile(existing, []byte("package main\n// v1b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u1.Record("new.txt", created)
	if err := os.WriteFile(created, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u1.Commit()

	// Turn 2: edits main.go to v2.
	u2 := newTurnUndo(h.engine.store.UndoDir(s.ID))
	u2.Record("main.go", existing)
	if err := os.WriteFile(existing, []byte("package main\n// v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u2.Commit()

	// Verify nothing was written inside the project folder besides main.go and new.txt.
	entries, err := os.ReadDir(h.project)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(beforeEntries)+2 {
		t.Fatalf("unexpected files written into project: got %d, want %d", len(entries), len(beforeEntries)+2)
	}

	// First undo reverts Turn 2 -> main.go back to v1b, new.txt still exists.
	r1, err := h.engine.Undo(s.ID)
	if err != nil {
		t.Fatalf("first Undo: %v", err)
	}
	if !slices.Equal(r1.Restored, []string{"main.go"}) || len(r1.Removed) != 0 || r1.Remaining != 1 {
		t.Fatalf("first Undo result = %+v", r1)
	}
	got, _ := os.ReadFile(existing)
	if string(got) != "package main\n// v1b\n" {
		t.Fatalf("main.go after first undo = %q", string(got))
	}

	// Second undo reverts Turn 1 -> main.go back to v0, new.txt removed.
	r2, err := h.engine.Undo(s.ID)
	if err != nil {
		t.Fatalf("second Undo: %v", err)
	}
	if !slices.Equal(r2.Restored, []string{"main.go"}) || !slices.Equal(r2.Removed, []string{"new.txt"}) || r2.Remaining != 0 {
		t.Fatalf("second Undo result = %+v", r2)
	}
	got, _ = os.ReadFile(existing)
	if string(got) != "package main\n// v0\n" {
		t.Fatalf("main.go after second undo = %q", string(got))
	}
	if _, err := os.Stat(created); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new.txt still exists after undo: err=%v", err)
	}

	// Third undo reports nothing left.
	if _, err := h.engine.Undo(s.ID); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("third Undo err = %v, want ErrNothingToUndo", err)
	}
}

func TestUndoRefusesWhenSessionIsBusy(t *testing.T) {
	h := newHarness(t)
	s := h.session(t)
	s.mu.Lock()
	s.state = StateStreaming
	s.mu.Unlock()

	if _, err := h.engine.Undo(s.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("Undo while running = %v, want ErrBusy", err)
	}
}
