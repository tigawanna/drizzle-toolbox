package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"

	"github.com/tigawanna/drizzle-toolbox/apps/erd/internal/session"
)

// connect serves a copy of the shop fixture over real HTTP and returns a function
// that calls a tool, as an agent would.
func connect(t *testing.T) (*session.Session, string, func(tool string, args map[string]any) (string, bool)) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../../../packages/drizzle-schema/testdata/shop")); err != nil {
		t.Fatal(err)
	}
	s := session.New(t.TempDir())
	web := httptest.NewServer(Handler(s))
	t.Cleanup(web.Close)
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).
		Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: web.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return s, dir, func(tool string, args map[string]any) (string, bool) {
		t.Helper()
		result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(tool, err)
		}
		return result.Content[0].(*mcp.TextContent).Text, !result.IsError
	}
}

func TestAgentEditsTheOpenProject(t *testing.T) {
	s, dir, call := connect(t)
	want := func(tool string, args map[string]any, parts ...string) {
		t.Helper()
		text, ok := call(tool, args)
		if !ok {
			t.Fatalf("%s failed: %s", tool, text)
		}
		for _, part := range parts {
			if !strings.Contains(text, part) {
				t.Errorf("%s: missing %q in:\n%s", tool, part, text)
			}
		}
	}
	if text, ok := call("get_schema", nil); ok || !strings.Contains(text, "no project is open") {
		t.Fatalf("with nothing open: %v %s", ok, text)
	}
	var events []session.Kind
	s.Listen(func(e session.Event) { events = append(events, e.Kind) })

	want("open_project", map[string]any{"path": dir}, "postgresql", "users (users in ", "userId: uuid \"user_id\" not null -> users.id on delete cascade")
	want("create_table", map[string]any{"name": "reviews", "columns": []map[string]any{
		{"key": "id", "type": "uuid", "primaryKey": true, "default": "random()"},
		{"key": "authorId", "type": "uuid", "notNull": true, "references": "users.id", "onDelete": "cascade"},
		{"key": "stars", "type": "integer", "default": "5"},
	}}, "authorId: uuid \"author_id\" not null -> users.id on delete cascade", "stars: integer default 5")
	want("link", map[string]any{"table": "reviews", "refTable": "orders"}, "-> orders.id")
	want("update_column", map[string]any{"table": "reviews", "column": "stars", "notNull": true}, "stars: integer not null default 5")
	want("get_changes", nil, "+export const reviews = pgTable(")

	if text, ok := call("create_table", map[string]any{"name": "broken", "columns": []map[string]any{
		{"key": "ghostId", "type": "uuid", "references": "ghosts.id"}}}); ok {
		t.Fatal("a reference to a missing table was accepted: " + text)
	}
	if text, _ := call("get_schema", nil); strings.Contains(text, "broken") {
		t.Fatal("a failed create_table left a table behind")
	}
	on, err := os.ReadFile(filepath.Join(dir, "schema", "orders.ts"))
	if err != nil || strings.Contains(string(on), "reviews") {
		t.Fatal("an edit reached the disk before save")
	}
	want("save", nil, "Wrote ")
	want("get_changes", nil, "No unsaved changes")
	want("undo", nil, "Undid")
	want("arrange", nil, "Arranged")
	want("show_table", map[string]any{"table": "users"}, "email")
	if events[0] != session.Opened || events[len(events)-1] != session.Reveal {
		t.Fatalf("the window heard %v", events)
	}
}

func TestWebPagesAreRefused(t *testing.T) {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader("{}"))
	r.Header.Set("Origin", "https://example.com")
	w := httptest.NewRecorder()
	Handler(session.New(t.TempDir())).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("got %d", w.Code)
	}
}

func TestAgentReadsRowsOnlyWhenAllowed(t *testing.T) {
	s, dir, call := connect(t)
	for name, text := range map[string]string{
		"drizzle.config.ts": `export default { schema: "./notes.ts", dialect: "sqlite", dbCredentials: { url: "file:notes.db" } };`,
		"notes.ts": `import { integer, sqliteTable, text } from "drizzle-orm/sqlite-core";
export const notes = sqliteTable("notes", { id: integer("id").primaryKey(), noteTitle: text("title") });`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	target, err := s.FindDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.db"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	data, _ := s.Database()
	if _, err := data.DB.Run(context.Background(), 1, "create table notes (id integer primary key, title text); insert into notes values (1, 'first'), (2, 'second')"); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshTables(context.Background()); err != nil {
		t.Fatal(err)
	}

	rows := map[string]any{"table": "notes", "filters": []any{map[string]any{"column": "noteTitle", "op": "contains", "value": "sec"}}}
	query := func(sql string) map[string]any { return map[string]any{"sql": sql} }
	for tool, args := range map[string]map[string]any{"get_rows": rows, "run_query": query("select 1")} {
		if text, ok := call(tool, args); ok || !strings.Contains(text, "switched off") {
			t.Errorf("%s answered without permission: %s", tool, text)
		}
	}
	s.Allow(func(d *session.Data) { d.Agents = true })
	if text, ok := call("get_rows", rows); !ok || !strings.Contains(text, "2\tsecond") || strings.Contains(text, "first") {
		t.Errorf("get_rows: %s", text)
	}
	if text, ok := call("run_query", query("select count(*) as n from notes")); !ok || !strings.Contains(text, "n\n2\n(1 rows") {
		t.Errorf("run_query: %s", text)
	}
	// Editing is on for the person here, which must not let an agent write.
	for _, sql := range []string{"delete from notes", "select 1; drop table notes", "with x as (select 1) insert into notes select 3, 'x'", "pragma user_version = 3", "attach 'x.db' as x"} {
		if text, ok := call("run_query", query(sql)); ok {
			t.Errorf("%s ran: %s", sql, text)
		}
	}
	if n, err := data.DB.Count(context.Background(), session.TableOf(mustTable(t, s)), nil); err != nil || n != 2 {
		t.Errorf("%d rows are left, %v", n, err)
	}
	s.Allow(func(d *session.Data) { d.Agents = false })
	if _, ok := call("get_rows", rows); ok {
		t.Error("an agent could read after it was switched off")
	}
}

func mustTable(t *testing.T, s *session.Session) *schema.Table {
	t.Helper()
	workspace, err := s.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	return workspace.Project().Table("notes")
}
