package session

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	_ "modernc.org/sqlite"
)

// notes makes a SQLite project whose database is one migration behind.
func notes(t *testing.T) *Session {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"drizzle.config.ts": `export default { schema: "./schema.ts", dialect: "sqlite", dbCredentials: { url: "file:notes.db" } };`,
		"schema.ts": `import { integer, primaryKey, sqliteTable, text } from "drizzle-orm/sqlite-core";
export const notes = sqliteTable("notes", { id: integer("id").primaryKey(), noteTitle: text("title").notNull(), pinned: integer("pinned", { mode: "boolean" }) });
export const tags = sqliteTable("tags", { note: integer("note"), name: text("name") }, (t) => [primaryKey({ columns: [t.note, t.name] })]);
export const later = sqliteTable("later", { id: integer("id").primaryKey() });`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "notes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`create table notes (id integer primary key, title text not null, old text); create table tags (name text); insert into notes values (1, 'one', null)`); err != nil {
		t.Fatal(err)
	}
	s := New(t.TempDir())
	if err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDatabase(t *testing.T) {
	s := notes(t)
	if _, err := s.Database(); !errors.Is(err, ErrNotConnected) {
		t.Fatal("a database is open before anyone asked:", err)
	}
	target, err := s.FindDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	data, err := s.Database()
	if err != nil || !data.Edit || data.Agents {
		t.Fatalf("a local database should start editable and closed to agents: %+v %v", data, err)
	}

	workspace, _ := s.Workspace()
	p := workspace.Project()
	fields, missing, ok := data.Fields(p.Table("notes"))
	var names []string
	for _, f := range fields {
		names = append(names, f.Name())
	}
	if !ok || !slices.Equal(names, []string{"id", "title", "old"}) || !slices.Equal(missing, []string{"pinned"}) || fields[2].Column != nil {
		t.Errorf("fields %v, missing %v, %v", names, missing, ok)
	}
	if key := KeyOf(p.Table("notes"), fields); !slices.Equal(key, []string{"id"}) {
		t.Errorf("key %v", key)
	}
	// Half a key would match several rows, so it is no key at all.
	fields, _, _ = data.Fields(p.Table("tags"))
	if key := KeyOf(p.Table("tags"), fields); key != nil {
		t.Errorf("a key with a missing column was used: %v", key)
	}
	if _, _, ok := data.Fields(p.Table("later")); ok {
		t.Error("a table that was never migrated was found")
	}

	// Another project must not be shown the first one's rows.
	if err := s.Open(filepath.Dir(workspace.Path())); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Database(); !errors.Is(err, ErrNotConnected) {
		t.Error("opening a project left the old database open")
	}
}
