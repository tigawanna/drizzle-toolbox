package database

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// scan walks SQL and calls code for each stretch that is neither a string, a
// quoted name nor a comment. A ";" inside those does not end a statement.
func scan(sql, family string, code func(start, end int)) {
	start := 0
	skip := func(from, to int) int {
		if from > start {
			code(start, from)
		}
		start = min(to, len(sql))
		return start
	}
	until := func(from int, close string) int {
		if at := strings.Index(sql[min(from, len(sql)):], close); at >= 0 {
			return from + at + len(close)
		}
		return len(sql)
	}
	for i := 0; i < len(sql); {
		rest := sql[i:]
		switch c := sql[i]; {
		case strings.HasPrefix(rest, "--"), c == '#' && family == "mysql":
			i = skip(i, until(i, "\n"))
		case strings.HasPrefix(rest, "/*"):
			i = skip(i, until(i+2, "*/"))
		case c == '\'' || c == '"' || c == '`' && family != "postgres" || c == '[' && family == "sqlite":
			quote := c
			if c == '[' {
				quote = ']'
			}
			// Only MySQL, and Postgres's E'...' strings, treat a backslash as an escape.
			escapes := family == "mysql" && c != '`' || family == "postgres" && c == '\'' && i > 0 && (sql[i-1] == 'e' || sql[i-1] == 'E')
			end := i + 1
			for end < len(sql) && sql[end] != quote {
				if escapes && sql[end] == '\\' {
					end++
				}
				end++
			}
			i = skip(i, end+1) // a doubled quote just starts another string
		case c == '$' && family == "postgres" && (i == 0 || !isWord(sql[i-1])):
			tag := strings.IndexByte(sql[i+1:], '$')
			if tag < 0 || strings.ContainsFunc(sql[i+1:i+1+tag], func(r rune) bool { return r > 127 || !isWord(byte(r)) }) {
				i++
				continue
			}
			mark := sql[i : i+tag+2] // $$ or $body$
			i = skip(i, until(i+len(mark), mark))
		default:
			i++
		}
	}
	skip(len(sql), len(sql))
}

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// words lists the bare words of a statement in lower case.
func words(sql, family string) []string {
	var out []string
	scan(sql, family, func(start, end int) {
		out = append(out, strings.FieldsFunc(strings.ToLower(sql[start:end]), func(r rune) bool { return r < 128 && !isWord(byte(r)) })...)
	})
	return out
}

// Split cuts a script into statements.
func Split(sql, family string) []string {
	var out []string
	from := 0
	add := func(to int) {
		if statement := strings.TrimSpace(sql[from:to]); len(words(statement, family)) > 0 {
			out = append(out, statement)
		}
	}
	scan(sql, family, func(start, end int) {
		for i := start; i < end; i++ {
			if sql[i] != ';' {
				continue
			}
			// A trigger has statements of its own, up to END.
			w := words(sql[from:i], family)
			if len(w) > 2 && w[0] == "create" && slices.Contains(w[1:min(4, len(w))], "trigger") && slices.Contains(w, "begin") && w[len(w)-1] != "end" {
				continue
			}
			add(i)
			from = i + 1
		}
	})
	add(len(sql))
	return out
}

var (
	readers = []string{"select", "with", "values", "table", "show", "explain", "describe", "desc", "pragma"}
	writers = []string{"insert", "update", "delete", "merge", "drop", "alter", "create", "truncate", "into", "replace"}
	pragmas = []string{"table_info", "table_xinfo", "table_list", "index_list", "index_info", "foreign_key_list"}
)

// readable returns the single statement in sql, or an error if it could write.
// The engines refuse writes too where they can. This is the only guard for
// Turso, and it stops statements such as COPY that get past a read-only transaction.
func (db *DB) readable(sql string) (string, error) {
	statements := Split(sql, db.Family)
	if len(statements) != 1 {
		return "", errors.New("give exactly one statement")
	}
	w := words(statements[0], db.Family)
	if !slices.Contains(readers, w[0]) {
		return "", fmt.Errorf("%s is not allowed here: only statements that read are", strings.ToUpper(w[0]))
	}
	for i, word := range w {
		if word == "replace" && (i+1 == len(w) || w[i+1] != "into") {
			continue // the replace() function
		}
		if slices.Contains(writers, word) {
			return "", fmt.Errorf("%s is not allowed here: only statements that read are. Put quotes around it if it is a name", strings.ToUpper(word))
		}
	}
	if w[0] == "pragma" && (len(w) < 2 || !slices.Contains(pragmas, w[1])) {
		return "", errors.New("only the PRAGMAs that describe tables are allowed here")
	}
	return statements[0], nil
}

// Warn says what a script would do that a person should confirm first, or "".
// That is losing whole tables on any database, and any write to one elsewhere.
func (db *DB) Warn(script string) string {
	var out []string
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	writes := false
	for _, statement := range Split(script, db.Family) {
		w := words(statement, db.Family)
		if _, err := db.readable(statement); err == nil || len(w) == 0 {
			continue
		}
		writes = true
		has := func(word string) bool { return slices.Contains(w, word) }
		switch first := w[0]; {
		case first == "drop", first == "alter" && has("drop"):
			add("drops part of the database")
		case first == "truncate":
			add("empties a table")
		// Only as the main verb: "on delete cascade" and "do update" are harmless.
		case (first == "delete" || first == "with" && has("delete")) && !has("where"):
			add("deletes every row of a table, because it has no WHERE")
		case (first == "update" || first == "with" && has("update")) && !has("where"):
			add("changes every row of a table, because it has no WHERE")
		}
	}
	if len(out) == 0 && writes && !db.Local {
		add("changes a database that is not on this machine")
	}
	return strings.Join(out, ", and ")
}
