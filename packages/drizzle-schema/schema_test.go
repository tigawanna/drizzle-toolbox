package schema

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// openCopy opens a throwaway copy of a fixture, so tests can save to it.
func openCopy(t *testing.T, fixture string) *Workspace {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", fixture))); err != nil {
		t.Fatal(err)
	}
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func text(t *testing.T, w *Workspace, file string) string {
	t.Helper()
	for _, f := range w.Project().Files {
		if filepath.Base(f) == file {
			s, err := w.overlay.Read(f)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	t.Fatalf("no file %s", file)
	return ""
}

func wantText(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(got, part) {
			t.Errorf("missing:\n%s\n\nin:\n%s", part, got)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, w *Workspace, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("got error %v, want one containing %q", err, part)
	}
	if n := len(w.Changes()); n != 0 {
		t.Fatalf("a refused edit left %d changed files", n)
	}
}

func TestLoadPostgres(t *testing.T) {
	p := openCopy(t, "shop").Project()
	if p.Dialect != "postgresql" || len(p.Tables) != 3 || len(p.Enums) != 1 {
		t.Fatalf("got %s, %d tables, %d enums", p.Dialect, len(p.Tables), len(p.Enums))
	}
	users := p.Table("users")
	if got := len(users.Columns); got != 6 {
		t.Fatalf("users has %d columns, want 6 with the spread ones", got)
	}
	email := users.Column("email")
	if email.Type != "varchar(255)" || !email.NotNull || !email.Unique || email.Default != "" {
		t.Errorf("email read wrongly: %+v", email)
	}
	if c := users.Column("createdAt"); c.Type != "timestamptz" || c.Default != "now()" || c.Name != "created_at" {
		t.Errorf("createdAt read wrongly: %+v", c)
	}
	if c := users.Column("role"); c.Type != "role" || c.Default != "'customer'" || len(c.EnumValues) != 2 {
		t.Errorf("role read wrongly: %+v", c)
	}
	if filepath.Base(users.File) != "users.ts" || filepath.Base(p.Table("orders").File) != "orders.ts" {
		t.Error("tables are matched to the wrong files")
	}
	if c := p.Table("orders").Checks[0]; c.Expression != `"total" >= 0` {
		t.Errorf("check expression is %q", c.Expression)
	}
	links := p.Links()
	if len(links) != 2 {
		t.Fatalf("got %d links, want 2: relations() repeats a foreign key", len(links))
	}
	if l := links[0]; l.OnDelete != "cascade" || l.Optional || l.OneToOne || !l.Inline {
		t.Errorf("orders link read wrongly: %+v", l)
	}
}

func TestLoadSQLite(t *testing.T) {
	p := openCopy(t, "notes").Project()
	if c := p.Table("folders").Column("displayName"); c.Name != "display_name" {
		t.Errorf("casing gave %q", c.Name)
	}
	links := p.Links()
	if len(links) != 2 {
		t.Fatalf("got %d links, want the self-reference and the relation", len(links))
	}
	if !links[1].Soft || links[1].From != "notes" || links[1].To != "folders" {
		t.Errorf("relation read wrongly: %+v", links[1])
	}
}

func TestAddColumn(t *testing.T) {
	w := openCopy(t, "shop")
	must(t, w.AddColumn("users", ColumnSpec{Key: "loginCount", Type: "integer", NotNull: true, Default: "0"}))
	wantText(t, text(t, w, "users.ts"),
		`import { integer, pgEnum, pgTable, text, uuid, varchar } from "drizzle-orm/pg-core";`,
		"  publicId: text(\"public_id\").$defaultFn(() => createId()),\n  loginCount: integer(\"login_count\").notNull().default(0),\n  ...timestamps,\n")

	must(t, w.AddColumn("orders", ColumnSpec{Key: "status", Type: "role", Default: "admin"}))
	wantText(t, text(t, w, "orders.ts"), "import { role, users } from \"./users\";", `    status: role("status").default("admin"),`)

	// A columns callback with casing: no name and no import.
	n := openCopy(t, "notes")
	must(t, n.AddColumn("notes", ColumnSpec{Key: "isPinned", Type: "boolean", Default: "false"}))
	wantText(t, text(t, n, "schema.ts"), `  isPinned: t.integer({ mode: "boolean" }).default(false),`)
	if c := n.Project().Table("notes").Column("isPinned"); c.Name != "is_pinned" {
		t.Errorf("new column is named %q", c.Name)
	}
}

func TestUpdateColumn(t *testing.T) {
	w := openCopy(t, "shop")
	yes, no, name, kind, none := true, false, "email_address", "text", ""
	must(t, w.UpdateColumn("users", "email", ColumnPatch{Name: &name, Type: &kind, Unique: &no}))
	wantText(t, text(t, w, "users.ts"), "  // Always lower case.\n  email: text(\"email_address\").notNull(), // checked by zod\n")

	must(t, w.UpdateColumn("orders", "total", ColumnPatch{Default: &none, Unique: &yes}))
	wantText(t, text(t, w, "orders.ts"), `total: integer("total").notNull().unique(),`)
}

func TestUpdateKeepsFormatting(t *testing.T) {
	w := openCopy(t, "shop")
	yes := true
	must(t, w.UpdateColumn("orders", "userId", ColumnPatch{Unique: &yes}))
	wantText(t, text(t, w, "orders.ts"), "uuid(\"user_id\")\n      .notNull()\n      .references(() => users.id, { onDelete: \"cascade\" })\n      .unique(),")
	must(t, w.UpdateColumn("orders", "note", ColumnPatch{Unique: &yes}))
	wantText(t, text(t, w, "orders.ts"), `note: text("note").$type<"a" | Map<string, () => void>>().unique(),`)
}

func TestRenameKeyFollowsEveryUse(t *testing.T) {
	w := openCopy(t, "shop")
	key := "customerId"
	must(t, w.UpdateColumn("orders", "userId", ColumnPatch{Key: &key}))
	wantText(t, text(t, w, "orders.ts"), `customerId: uuid("user_id")`, "on(t.customerId, t.total.desc())", "fields: [orders.customerId]")
	if c := w.Project().Table("orders").Column("customerId"); c.Name != "user_id" {
		t.Errorf("the database name moved to %q", c.Name)
	}

	uid := "uid"
	must(t, w.UpdateColumn("users", "id", ColumnPatch{Key: &uid}))
	wantText(t, text(t, w, "orders.ts"), "references(() => users.uid, {", "references: [users.uid]")
}

func TestRemoveColumn(t *testing.T) {
	w := openCopy(t, "shop")
	wantError(t, w, w.RemoveColumn("orders", "userId"), "still uses orders.userId")
	wantError(t, w, w.RemoveColumn("order_items", "line"), "index, key or check")
	wantError(t, w, w.RemoveColumn("users", "id"), "points at this column")
	wantError(t, w, w.RemoveColumn("users", "createdAt"), "spread")
	must(t, w.RemoveColumn("users", "email"))
	got := text(t, w, "users.ts")
	if strings.Contains(got, "lower case") || strings.Contains(got, "checked by zod") {
		t.Errorf("the column's comments were left behind:\n%s", got)
	}
	wantText(t, got, "defaultRandom(),\n  role: role(")
}

func TestTables(t *testing.T) {
	w := openCopy(t, "shop")
	id, err := w.AddTable("blog_posts", "", nil)
	must(t, err)
	wantText(t, text(t, w, "orders.ts"), "\nexport const blogPosts = pgTable(\"blog_posts\", {\n  id: uuid(\"id\").primaryKey().defaultRandom(),\n});\n")
	key, err := w.LinkTables(id, "users", "cascade")
	must(t, err)
	if key != "userId" {
		t.Errorf("new key column is %s", key)
	}
	wantText(t, text(t, w, "orders.ts"), `userId: uuid("user_id").notNull().references(() => users.id, { onDelete: "cascade" }),`)

	renamed, err := w.RenameTable(id, "articles")
	must(t, err)
	must(t, w.RemoveTable(renamed))
	if got, want := text(t, w, "orders.ts"), w.disk[w.Project().Table("orders").File]; got != want {
		t.Errorf("adding and removing a table did not come back to the original:\n%s", got)
	}

	fresh := openCopy(t, "shop")
	wantError(t, fresh, fresh.RemoveTable("users"), "points at this table")
	_, err = fresh.AddTable("class", "", nil)
	wantError(t, fresh, err, "cannot name a table")
	_, err = fresh.AddTable("users", "", nil)
	wantError(t, fresh, err, "already")
}

func TestLinks(t *testing.T) {
	w := openCopy(t, "notes")
	must(t, w.AddReference(ReferenceSpec{Table: "notes", Column: "folderId", RefTable: "folders", RefColumn: "id", OnDelete: "set null"}))
	wantText(t, text(t, w, "schema.ts"), `folderId: t.integer().references(() => folders.id, { onDelete: "set null" }),`)
	if links := w.Project().Links(); len(links) != 2 || links[1].Soft {
		t.Errorf("the relation should now be a real key: %+v", links[1])
	}
	must(t, w.RemoveReference("notes", "folderId"))
	if len(w.Changes()) != 0 {
		t.Error("linking and unlinking did not come back to the original")
	}

	shop := openCopy(t, "shop")
	wantError(t, shop, shop.RemoveReference("order_items", "orderId"), "not written on")
	must(t, shop.AddReference(ReferenceSpec{Table: "users", Column: "publicId", RefTable: "users", RefColumn: "id"}))
	wantText(t, text(t, shop, "users.ts"), "type AnyPgColumn", ".references((): AnyPgColumn => users.id)")
}

func TestUndoRedoAndSave(t *testing.T) {
	w := openCopy(t, "shop")
	must(t, w.AddColumn("users", ColumnSpec{Key: "bio", Type: "text"}))
	must(t, w.Undo())
	if w.Project().Table("users").Column("bio") != nil || len(w.Changes()) != 0 {
		t.Fatal("undo left the column")
	}
	must(t, w.Redo())
	saved, err := w.Save()
	must(t, err)
	if len(saved) != 1 || len(w.Changes()) != 0 {
		t.Fatalf("saved %v, %d changes left", saved, len(w.Changes()))
	}
	again, err := Open(w.Path())
	must(t, err)
	if again.Project().Table("users").Column("bio") == nil {
		t.Fatal("the saved column is not on disk")
	}

	// Someone else edits the file: saving over it would lose their work.
	must(t, w.AddColumn("users", ColumnSpec{Key: "age", Type: "integer"}))
	must(t, os.WriteFile(saved[0], []byte("// edited elsewhere\n"), 0o644))
	if _, err := w.Save(); !errors.Is(err, ErrDiskChanged) {
		t.Fatalf("got %v, want ErrDiskChanged", err)
	}
}

// Values from a form or an agent must stay data: none may become code.
func TestValuesCannotInjectCode(t *testing.T) {
	w := openCopy(t, "shop")
	for _, spec := range []ColumnSpec{
		{Key: "x: text(), y", Type: "text"},
		{Key: "x", Type: "text(); evil("},
		{Key: "x", Type: "integer", Default: "process.exit()"},
		{Key: "x", Type: "jsonb", Default: "evil()"},
		{Key: "x", Type: "text", Default: "sql`a`); evil(`b`"},
	} {
		if err := w.AddColumn("users", spec); err == nil {
			t.Errorf("accepted %+v", spec)
		}
	}
	must(t, w.AddColumn("users", ColumnSpec{Key: "x", Name: `a"b`, Type: "text", Default: `"); evil("`}))
	if c := w.Project().Table("users").Column("x"); c.Name != `a"b` {
		t.Errorf("name came back as %q", c.Name)
	}
}

func TestSnakeCase(t *testing.T) {
	for in, want := range map[string]string{"createdAt": "created_at", "userID": "user_id", "HTMLBody": "html_body", "address2": "address2", "blog posts": "blog_posts"} {
		if got := SnakeCase(in); got != want {
			t.Errorf("SnakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUndoAfterSave(t *testing.T) {
	w := openCopy(t, "shop")
	before := text(t, w, "users.ts")
	must(t, w.AddColumn("users", ColumnSpec{Key: "nickname", Type: "text"}))
	_, err := w.Save()
	must(t, err)
	must(t, w.Undo())
	if text(t, w, "users.ts") != before || w.Project().Table("users").Column("nickname") != nil {
		t.Fatal("undo did not go back past the save")
	}
	if len(w.Changes()) != 1 {
		t.Fatal("undoing a saved edit has to count as unsaved")
	}
	_, err = w.Save()
	must(t, err)
	must(t, w.Reload(false))
	if w.Project().Table("users").Column("nickname") != nil {
		t.Fatal("the saved file still has the column")
	}
}

func TestGroup(t *testing.T) {
	w := openCopy(t, "shop")
	add := func(key string) error { return w.AddColumn("users", ColumnSpec{Key: key, Type: "text"}) }
	must(t, w.Group("Two columns", func() error { return errors.Join(add("one"), add("two")) }))
	if label, _ := w.CanUndo(); label != "Two columns" {
		t.Fatalf("label %q", label)
	}
	must(t, w.Undo())
	if len(w.Changes()) != 0 {
		t.Fatal("a group should undo in one step")
	}
	err := w.Group("Half", func() error { return errors.Join(add("one"), add("bad key")) })
	wantError(t, w, err, "TypeScript name")
	if w.Project().Table("users").Column("one") != nil || len(w.Changes()) != 0 {
		t.Fatal("a failed group left something behind")
	}
	if _, ok := w.CanRedo(); !ok {
		t.Fatal("a failed group should keep what could be redone")
	}
}

func TestRemoveTableWithoutSemicolons(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "schema.ts")
	source := `import { pgTable, text } from "drizzle-orm/pg-core"

export const tags = pgTable("tags", { id: text().primaryKey() })
export const notes = pgTable("notes", { id: text().primaryKey() })

export type Tag = typeof tags.$inferSelect
export type NewTag = Partial<typeof tags.$inferInsert> & {
  extra: string
}
export type Note = typeof notes.$inferSelect

export function hello() { return "kept" }
`
	must(t, os.WriteFile(file, []byte(source), 0o644))
	w, err := Open(file)
	must(t, err)
	must(t, w.RemoveTable("tags"))
	want := `import { pgTable, text } from "drizzle-orm/pg-core"

export const notes = pgTable("notes", { id: text().primaryKey() })

export type Note = typeof notes.$inferSelect

export function hello() { return "kept" }
`
	if got := text(t, w, "schema.ts"); got != want {
		t.Fatalf("got:\n%s", got)
	}
}

func TestRenameInsideTemplates(t *testing.T) {
	w := openCopy(t, "shop")
	key := "grandTotal"
	must(t, w.UpdateColumn("orders", "total", ColumnPatch{Key: &key}))
	wantText(t, text(t, w, "orders.ts"), "sql`${t.grandTotal} >= 0`", "t.grandTotal.desc()")
	if got := w.Project().Table("orders").Checks[0].Expression; got != `"total" >= 0` {
		t.Fatalf("the check became %q", got)
	}
	name := "sum"
	must(t, w.UpdateColumn("orders", key, ColumnPatch{Name: &name}))
	if got := w.Project().Table("orders").Checks[0].Expression; got != `"sum" >= 0` {
		t.Fatalf("the check became %q", got)
	}
	_, err := w.Save()
	must(t, err)
	wantError(t, w, w.RemoveColumn("orders", key), "still uses grandTotal")
}

// Uses that a search for object.key cannot see have to stop the edit.
func TestHiddenUsesStopTheEdit(t *testing.T) {
	for _, use := range []string{"({ total }) => [check(\"c\", sql`${total} > 0`)]", "(t) => [check(\"c\", sql`${t[\"total\"]} > 0`)]"} {
		file := filepath.Join(t.TempDir(), "schema.ts")
		must(t, os.WriteFile(file, []byte(`import { sql } from "drizzle-orm";
import { check, integer, pgTable } from "drizzle-orm/pg-core";
export const carts = pgTable("carts", { id: integer().primaryKey(), total: integer("total") }, `+use+`);
`), 0o644))
		w, err := Open(file)
		must(t, err)
		key := "sum"
		if err := w.UpdateColumn("carts", "total", ColumnPatch{Key: &key}); err == nil {
			t.Errorf("renamed despite %s:\n%s", use, text(t, w, "schema.ts"))
		}
		if err := w.RemoveColumn("carts", "total"); err == nil {
			t.Errorf("removed despite %s", use)
		}
	}
}

func TestMySQL(t *testing.T) {
	file := filepath.Join(t.TempDir(), "schema.ts")
	must(t, os.WriteFile(file, []byte(`import { int, mysqlEnum, mysqlTable, varchar } from "drizzle-orm/mysql-core";
export const users = mysqlTable("users", {
  id: int().autoincrement().primaryKey(),
  role: mysqlEnum(["admin", "guest"]).default("guest"),
  state: mysqlEnum("user_state", ["on", "off"]).notNull(),
  name: varchar({ length: 80 }).notNull(),
});
`), 0o644))
	w, err := Open(file)
	must(t, err)
	users := w.Project().Table("users")
	if w.Project().Dialect != "mysql" || users.Column("role").Type != "enum" || users.Column("state").Name != "user_state" ||
		strings.Join(users.Column("role").EnumValues, ",") != "admin,guest" {
		t.Fatalf("%s %+v %+v", w.Project().Dialect, users.Column("role"), users.Column("state"))
	}
	yes := true
	must(t, w.UpdateColumn("users", "role", ColumnPatch{NotNull: &yes}))
	_, err = w.AddTable("posts", "", nil)
	must(t, err)
	_, err = w.LinkTables("posts", "users", "cascade")
	must(t, err)
	_, err = w.LinkTables("users", "posts", "")
	must(t, err)
	wantText(t, text(t, w, "schema.ts"), `role: mysqlEnum(["admin", "guest"]).default("guest").notNull()`,
		`export const posts = mysqlTable("posts", {`, `userId: int("user_id").notNull().references(() => users.id, { onDelete: "cascade" })`,
		`postId: bigint("post_id", { mode: "number", unsigned: true }).notNull().references((): AnyMySqlColumn => posts.id)`)
}

func TestNewTableFollowsCallbackStyle(t *testing.T) {
	w := openCopy(t, "notes")
	id, err := w.AddTable("labels", "", nil)
	must(t, err)
	_, err = w.LinkTables(id, "folders", "")
	must(t, err)
	wantText(t, text(t, w, "schema.ts"), `export const labels = sqliteTable("labels", (t) => ({
  id: t.text().primaryKey().$defaultFn(() => crypto.randomUUID()),
  folderId: t.integer().notNull().references(() => folders.id),
}));`)
}

func TestRenameInDefineRelations(t *testing.T) {
	w := openCopy(t, "notes")
	key := "parentFolder"
	must(t, w.UpdateColumn("notes", "folderId", ColumnPatch{Key: &key}))
	wantText(t, text(t, w, "schema.ts"), `parentFolder: t.integer("folder_id")`, "from: r.notes.parentFolder, to: r.folders.id")
}
