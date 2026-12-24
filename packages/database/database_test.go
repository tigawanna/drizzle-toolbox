package database

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ptr(s string) *string { return &s }

// Each engine gets the same table, in its own words.
var tables = map[string]string{
	"postgres": `create type mood as enum ('ok', 'bad'); create table people (id uuid primary key default gen_random_uuid(), name text not null,
		age int, score numeric(10,2), active boolean default true, seen timestamptz, tags text[], extra jsonb, raw bytea, mood mood)`,
	"mysql": `create table people (id char(36) primary key default (uuid()), name varchar(80) not null,
		age int, score decimal(10,2), active boolean default true, seen datetime, tags text, extra json, raw blob, mood enum('ok','bad'))`,
	"sqlite": `create table people (id text primary key not null default (lower(hex(randomblob(8)))), name text not null,
		age integer, score real, active integer default 1, seen integer, tags text, extra text, raw blob, mood text)`,
}

// engines opens every database there is to test with. SQLite and the Turso
// stand-in always run; servers run when their URL is given.
func engines(t *testing.T) map[string]Target {
	file := filepath.Join(t.TempDir(), "with space.db")
	must(t, os.WriteFile(file, nil, 0o644))
	out := map[string]Target{"sqlite": {Dialect: "sqlite", URL: "file:" + file}, "turso": {Dialect: "turso", URL: fakeTurso(t), Token: "sesame"}}
	if url := os.Getenv("TEST_POSTGRES_URL"); url != "" {
		out["postgres"] = Target{Dialect: "postgresql", URL: url}
	}
	if url := os.Getenv("TEST_MYSQL_URL"); url != "" {
		out["mysql"] = Target{Dialect: "mysql", URL: url}
	}
	return out
}

func TestEngines(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for name, target := range engines(t) {
		t.Run(name, func(t *testing.T) {
			db, err := Open(ctx, target)
			must(t, err)
			defer db.Close()
			run := func(sql string) []*Result {
				t.Helper()
				out, err := db.Run(ctx, 100, sql)
				must(t, err)
				return out
			}
			run("drop table if exists people")
			if db.Family == "postgres" {
				run("drop type if exists mood")
			}
			run(tables[db.Family])
			people := Table{Name: "people"}

			live, err := db.Tables(ctx)
			must(t, err)
			if got := live[people]; len(got) != 10 || got[0].Name != "id" || got[2].Name != "age" {
				t.Fatalf("columns are %v", got)
			} else if !got[0].Default || !got[0].NotNull || !got[1].NotNull || got[1].Default || got[2].NotNull || !got[4].Default {
				t.Fatalf("defaults and nulls are %+v", got)
			}

			// Insert, with text for every type, NULL, and defaults.
			tags, seen := `["a","b"]`, "2026-01-02 03:04:05"
			if db.Family == "postgres" {
				tags = `{a,b}`
			}
			active, err := Check(db.Family, live[people][4].Type, "false")
			must(t, err)
			var insert []Change
			for i, who := range []string{"Ada", "50%_off", `O'Brien "x" \ ; -- 🙂`, "ada b"} {
				set := []Cell{{"id", ptr(fmt.Sprintf("00000000-0000-0000-0000-00000000000%d", i))}, {"name", &who}, {"age", ptr(fmt.Sprint(30 + i))}}
				if i == 0 {
					set = append(set, Cell{"score", ptr("12.50")}, Cell{"active", &active}, Cell{"seen", &seen}, Cell{"tags", &tags}, Cell{"extra", ptr(`{"k": 1}`)}, Cell{"mood", ptr("ok")})
				}
				insert = append(insert, Change{Kind: Insert, Table: people, Set: set})
			}
			must(t, db.Apply(ctx, insert))
			must(t, db.Apply(ctx, []Change{{Kind: Insert, Table: people, Set: []Cell{{"name", ptr("no id")}, {"age", nil}}}}))

			names := func(v View) []string {
				t.Helper()
				v.Table, v.Columns, v.Key, v.Limit = people, []string{"name", "age"}, []string{"id"}, cmp.Or(v.Limit, 10)
				r, err := db.Rows(ctx, v)
				must(t, err)
				n, err := db.Count(ctx, people, v.Filters)
				must(t, err)
				if v.Offset == 0 && !r.More && int(n) != len(r.Rows) {
					t.Fatalf("count is %d for %d rows", n, len(r.Rows))
				}
				var out []string
				for _, row := range r.Rows {
					out = append(out, row[0].Text)
				}
				return out
			}
			for _, c := range []struct {
				filter Filter
				want   []string
			}{
				{Filter{"name", Equals, "Ada"}, []string{"Ada"}},
				{Filter{"name", Contains, "%_"}, []string{"50%_off"}},
				{Filter{"name", Contains, "ADA"}, []string{"Ada", "ada b"}},
				{Filter{"name", Contains, `\`}, []string{`O'Brien "x" \ ; -- 🙂`}},
				{Filter{"name", StartsWith, "o'"}, []string{`O'Brien "x" \ ; -- 🙂`}},
				{Filter{"age", Greater, "31"}, []string{`O'Brien "x" \ ; -- 🙂`, "ada b"}},
				{Filter{"age", OneOf, "30, 33"}, []string{"Ada", "ada b"}},
				{Filter{"age", IsNull, ""}, []string{"no id"}},
				{Filter{"id", Equals, "00000000-0000-0000-0000-000000000001"}, []string{"50%_off"}},
				{Filter{"name", Equals, "x' or '1'='1"}, nil},
			} {
				if got := names(View{Filters: []Filter{c.filter}, Sort: []Sort{{Column: "age"}}}); !slices.Equal(got, c.want) {
					t.Errorf("%v gives %q, want %q", c.filter, got, c.want)
				}
			}
			byAge := View{Filters: []Filter{{"age", NotNull, ""}}, Sort: []Sort{{"age", true}}, Limit: 3}
			if got := names(byAge); len(got) != 3 || got[0] != "ada b" {
				t.Errorf("first page is %q", got)
			}
			byAge.Offset = 3
			if got := names(byAge); !slices.Equal(got, []string{"Ada"}) {
				t.Errorf("second page is %q", got)
			}

			// What was written comes back as the same text.
			r, err := db.Rows(ctx, View{Table: people, Columns: []string{"score", "active", "tags", "mood", "raw"}, Filters: []Filter{{"name", Equals, "Ada"}}, Limit: 1})
			must(t, err)
			row := r.Rows[0]
			if !strings.HasPrefix(row[0].Text, "12.5") || row[2].Text != tags || row[3].Text != "ok" || !row[4].Null || !slices.Contains([]string{"0", "f"}, row[1].Text) {
				t.Errorf("read back %v", row)
			}

			// Updating a row to what it already is still counts as finding it.
			key := []Cell{{"id", ptr("00000000-0000-0000-0000-000000000000")}}
			for range 2 {
				must(t, db.Apply(ctx, []Change{{Kind: Update, Table: people, Key: key, Set: []Cell{{"name", ptr("Ada L")}, {"mood", nil}}}}))
			}
			// One bad change undoes the good one before it.
			err = db.Apply(ctx, []Change{
				{Kind: Update, Table: people, Key: key, Set: []Cell{{"name", ptr("changed")}}},
				{Kind: Delete, Table: people, Key: []Cell{{"id", ptr("00000000-0000-0000-0000-000000000099")}}},
			})
			if err != ErrRowGone {
				t.Errorf("a missing row gives %v", err)
			}
			if err = db.Apply(ctx, []Change{{Kind: Update, Table: people, Key: key, Set: []Cell{{"name", nil}}}}); err == nil {
				t.Error("a NOT NULL column took NULL")
			}
			if err = db.Apply(ctx, []Change{{Kind: Delete, Table: people}}); err == nil {
				t.Error("a delete with no key was allowed")
			}
			if got := names(View{Filters: []Filter{{"age", Equals, "30"}}}); !slices.Equal(got, []string{"Ada L"}) {
				t.Errorf("after a failed save the row is %q", got)
			}
			must(t, db.Apply(ctx, []Change{{Kind: Delete, Table: people, Key: key}}))

			// Scripts.
			out := run("update people set age = 50; select name from people where age = 50 -- done;\n; ")
			if len(out) != 2 || out[0].Affected != 4 || len(out[1].Rows) != 4 || out[1].Columns[0].Name != "name" {
				t.Errorf("script gave %+v", out)
			}
			run("begin; delete from people") // never committed
			if got := names(View{}); len(got) != 4 {
				t.Errorf("an unfinished transaction left %d rows", len(got))
			}
			if out, err := db.Run(ctx, 2, "select name from people"); err != nil || len(out[0].Rows) != 2 || !out[0].More {
				t.Errorf("the limit gave %v %v", out, err)
			}

			// Reading only.
			if _, err := db.Query(ctx, 10, "select count(*), 'delete; from' from people;"); err != nil {
				t.Error(err)
			}
			for _, sql := range []string{"delete from people", "select 1; drop table people", "with x as (select 1) delete from people",
				"/* hi */ update people set age = 1", "begin", "", "select * into copy from people", "pragma query_only = off", "copy people to program 'x'"} {
				if _, err := db.Query(ctx, 10, sql); err == nil {
					t.Errorf("%q was allowed", sql)
				}
			}
			if name != "turso" { // the database's own refusal, without the check on the words
				if _, err := db.engine.query(ctx, true, 10, "delete from people"); err == nil {
					t.Error("the read-only connection can write")
				}
			}
		})
	}
}

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		family, sql string
		want        int
	}{
		{"postgres", "select ';'; select $$ a; b $$; select $x$ ; $$ ; $x$ -- ;\n;", 3},
		{"postgres", `select E'it\'s; one'; select 'back\'; select 2`, 3},
		{"mysql", "select 'it\\'s; one'; # no; \n select `a;b`", 2},
		{"sqlite", "create trigger t after insert on a begin update b set c = 1; delete from d; end; select [a;b]", 2},
		{"sqlite", " ; /* ; */ ; -- ;", 0},
	} {
		if got := Split(c.sql, c.family); len(got) != c.want {
			t.Errorf("%s splits into %d: %q", c.sql, len(got), got)
		}
	}
}

func TestDescribeHidesSecrets(t *testing.T) {
	for _, c := range []struct {
		target Target
		label  string
		local  bool
	}{
		{Target{Dialect: "postgresql", URL: "postgres://me:hunter2@db.example.com:5432/shop?x=1"}, "db.example.com:5432/shop", false},
		{Target{Dialect: "mysql", URL: "mysql://root:hunter2@127.0.0.1/shop"}, "127.0.0.1/shop", true},
		{Target{Dialect: "postgresql", URL: "postgres://me:hunter2@%zz"}, "postgresql database", false},
		{Target{Dialect: "sqlite", URL: "file:../../x/local.db", Dir: "/a/b/c"}, "/a/x/local.db", true},
		{Target{Dialect: "sqlite", URL: "data/local.db", Dir: "/a"}, "data/local.db", true},
		{Target{Dialect: "turso", URL: "libsql://x.turso.io?authToken=hunter2"}, "x.turso.io", false},
	} {
		label, local := Describe(c.target)
		if label != c.label || local != c.local {
			t.Errorf("%s is %q %v", c.target.Dialect, label, local)
		}
	}
	for _, target := range []Target{
		{Dialect: "postgresql", URL: "postgres://me:hunter2@127.0.0.1:1/x"}, {Dialect: "mysql", URL: "mysql://me:hunter2@127.0.0.1:1/x"},
		{Dialect: "turso", URL: "http://127.0.0.1:1?authToken=hunter2"}, {Dialect: "sqlite", URL: "/nope/hunter.db"},
	} {
		_, err := Open(t.Context(), target)
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: error is %v", target.Dialect, err)
		}
	}
}

func TestCheck(t *testing.T) {
	for _, c := range [][3]string{{"integer", "true", "1"}, {"integer", " 5 ", "5"}, {"text", "true", "true"}, {"tinyint(1)", "false", "0"}} {
		if got, err := Check("sqlite", c[0], c[1]); err != nil || got != c[2] {
			t.Errorf("%v gives %q %v", c, got, err)
		}
	}
	if _, err := Check("postgres", "numeric(10,2)", "Fresh"); err == nil {
		t.Error("a word went into a Postgres number")
	}
	if got, err := Check("postgres", "numeric", "NaN"); err != nil || got != "NaN" {
		t.Error("Postgres numbers can be NaN:", err)
	}
	if _, err := Check("sqlite", "integer", "abc"); err == nil {
		t.Error("abc went into an integer")
	}
}

// fakeTurso answers Turso's HTTP protocol from a SQLite file. Its messages follow
// the encoder and decoder in @libsql/hrana-client, Turso's own library. It is not
// a real server, so what that adds, such as limits, is not tested.
func fakeTurso(t *testing.T) string {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "turso.db"))
	must(t, err)
	server := httptest.NewServer(fakeTursoHandler(db))
	t.Cleanup(func() { server.Close(); db.Close() })
	return strings.Replace(server.URL, "http://", "ws://", 1)
}

func fakeTursoHandler(db *sql.DB) http.Handler {
	var mu sync.Mutex
	streams, next := map[string]*sql.Conn{}, 0
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/v2/pipeline" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sesame" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		var in struct {
			Baton    *string
			Requests []hranaRequest
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctx := context.Background()
		var conn *sql.Conn
		if in.Baton != nil {
			conn = streams[*in.Baton]
			delete(streams, *in.Baton)
		} else {
			conn, _ = db.Conn(ctx)
		}
		if conn == nil {
			http.Error(w, "unknown baton", http.StatusBadRequest)
			return
		}
		results := []any{}
		open := true
		for _, q := range in.Requests {
			response := map[string]any{"type": q.Type}
			if q.Type == "close" {
				open = false
				_, _ = conn.ExecContext(ctx, "ROLLBACK")
				conn.Close()
			} else {
				result, err := fakeExecute(ctx, conn, q.Stmt)
				if err != nil {
					results = append(results, map[string]any{"type": "error", "error": map[string]any{"message": err.Error(), "code": "SQLITE_ERROR"}})
					continue
				}
				response["result"] = result
			}
			results = append(results, map[string]any{"type": "ok", "response": response})
		}
		var baton any
		if open {
			next++
			baton = fmt.Sprint("b", next)
			streams[baton.(string)] = conn
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"baton": baton, "base_url": nil, "results": results})
	})
}

func fakeExecute(ctx context.Context, conn *sql.Conn, s *hranaStatement) (any, error) {
	var args []any
	for _, a := range s.Args {
		args = append(args, a.Value)
	}
	rows, err := conn.QueryContext(ctx, s.SQL, args...)
	if err != nil {
		return nil, err
	}
	got, err := readRows(rows, 1000)
	if err != nil {
		return nil, err
	}
	cols, out := []any{}, [][]any{}
	for _, c := range got.Columns {
		cols = append(cols, map[string]any{"name": c.Name, "decltype": c.Type})
	}
	for _, row := range got.Rows {
		var cells []any
		for _, v := range row {
			if v.Null {
				cells = append(cells, map[string]any{"type": "null"})
			} else {
				cells = append(cells, map[string]any{"type": "text", "value": v.Text})
			}
		}
		out = append(out, cells)
	}
	var changed int64
	must := conn.QueryRowContext(ctx, "select changes()").Scan(&changed)
	return map[string]any{"cols": cols, "rows": out, "affected_row_count": changed, "last_insert_rowid": nil}, must
}

func TestExport(t *testing.T) {
	r := &Result{Columns: []Column{{Name: "n", Type: "int8"}, {Name: "ok", Type: "bool"}, {Name: "x", Type: "jsonb"}, {Name: "s", Type: "text"}},
		Rows: [][]Value{{{Text: "12"}, {Text: "t"}, {Text: `{"a":1}`}, {Text: "a, \"b\"\n<c>"}}, {{Text: "9007199254740993"}, {Null: true}, {Text: "oops"}, {Text: ""}}}}
	var js, table strings.Builder
	must(t, WriteJSON(&js, r))
	must(t, WriteCSV(&table, r))
	if want := "[\n  {\"n\": 12, \"ok\": true, \"x\": {\"a\":1}, \"s\": \"a, \\\"b\\\"\\n<c>\"},\n  {\"n\": \"9007199254740993\", \"ok\": null, \"x\": \"oops\", \"s\": \"\"}\n]\n"; js.String() != want {
		t.Errorf("JSON is\n%s\nwant\n%s", js.String(), want)
	}
	if want := "n,ok,x,s\n12,t,\"{\"\"a\"\":1}\",\"a, \"\"b\"\"\n<c>\"\n9007199254740993,,oops,\n"; table.String() != want {
		t.Errorf("CSV is\n%s", table.String())
	}
}

func TestWarn(t *testing.T) {
	here, away := &DB{Family: "postgres", Local: true}, &DB{Family: "postgres"}
	for sql, want := range map[string][2]bool{
		"select 1":                                                 {false, false},
		"delete from a":                                            {true, true},
		"delete from a where id = 1":                               {false, true},
		"select 1; update a set b = 'where'":                       {true, true},
		"with x as (delete from a returning 1) select 1":           {true, true},
		"insert into a values (1) on conflict do update set b = 1": {false, true},
		"create table a (b int references c on delete cascade)":    {false, true},
		"alter table a drop column b":                              {true, true},
		"truncate a":                                               {true, true},
	} {
		if got := here.Warn(sql) != ""; got != want[0] {
			t.Errorf("%q on this machine: warned %v", sql, got)
		}
		if got := away.Warn(sql) != ""; got != want[1] {
			t.Errorf("%q elsewhere: warned %v", sql, got)
		}
	}
}
