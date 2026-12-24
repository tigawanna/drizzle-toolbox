package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/diagram"
)

func open(t *testing.T) (*Session, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../../../packages/drizzle-schema/testdata/shop")); err != nil {
		t.Fatal(err)
	}
	s := New(t.TempDir())
	if err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestLayoutIsRemembered(t *testing.T) {
	s, dir := open(t)
	if err := s.Move(map[string]diagram.Point{"users": {X: 40, Y: 60}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RenameTable("users", "people"); err != nil {
		t.Fatal(err)
	}
	if at := s.Positions()["people"]; at.X != 40 || at.Y != 60 {
		t.Fatalf("a renamed table moved to %v", at)
	}
	if err := s.Open(dir); err == nil {
		t.Fatal("opening another project dropped unsaved edits")
	}
	again := New(s.stateDir)
	if err := again.Open(dir); err != nil {
		t.Fatal(err)
	}
	if at := again.Positions()["users"]; at.X != 40 {
		t.Fatalf("after reopening, users is at %v", at)
	}
	if len(again.Recent()) != 1 {
		t.Fatalf("recent projects: %v", again.Recent())
	}
}

func TestOutsideEditsAreLoaded(t *testing.T) {
	s, dir := open(t)
	file := filepath.Join(dir, "schema", "users.ts")
	rewrite := func(old, new string, at time.Time) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		// Set the time, since two writes can land within one tick of the clock.
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(`"users"`, `"members"`, time.Now().Add(time.Minute))
	s.check()
	w, _ := s.Workspace()
	if w.Project().Table("members") == nil {
		t.Fatal("the edit made outside was not loaded")
	}

	// With something unsaved, the file on disk must not replace it.
	if err := s.Edit(func(w *schema.Workspace) error {
		return w.AddColumn("members", schema.ColumnSpec{Key: "nickname", Type: "text"})
	}); err != nil {
		t.Fatal(err)
	}
	rewrite(`"members"`, `"people"`, time.Now().Add(2*time.Minute))
	s.check()
	if w.Project().Table("members").Column("nickname") == nil {
		t.Fatal("an unsaved edit was lost")
	}
	if _, err := s.Save(); err == nil {
		t.Fatal("saving overwrote an edit made outside")
	}
	// Once the edit is undone the file on disk wins.
	if err := s.Edit((*schema.Workspace).Undo); err != nil {
		t.Fatal(err)
	}
	s.check()
	if w.Project().Table("people") == nil {
		t.Fatal("the outside edit was not picked up after undo")
	}
}
