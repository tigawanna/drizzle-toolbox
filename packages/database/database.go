// Package database reads and changes the rows of the database behind a Drizzle
// schema: Postgres, MySQL, SQLite files and Turso.
//
// Every value travels as text, the way the database itself writes it. That keeps
// a uuid, a numeric or a timestamp exact, where turning it into a Go value and
// back could change it, and it is what the screen shows anyway.
package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// Target says which database to open. URL and Token are secrets.
type Target struct {
	Dialect string // as in drizzle.config: postgresql, mysql, sqlite, turso...
	Driver  string
	URL     string
	Token   string
	Dir     string // what a relative file path is relative to
}

// Value is one cell.
type Value struct {
	Text   string
	Null   bool
	Binary bool // Text is a description, not something that can be written back
}

// Column is one column of a result or a table.
type Column struct {
	Name string
	Type string
	// Tables fills these in; a result leaves them false.
	NotNull bool
	Default bool // the database fills it in when an insert leaves it out
}

// Result is what a statement returned.
type Result struct {
	Columns  []Column
	Rows     [][]Value
	Affected int64 // rows changed, or -1 when the database did not say
	More     bool  // there were more rows than the limit
	Took     time.Duration
}

// engine is one kind of database. The rest of the package only writes SQL.
type engine interface {
	// query runs one statement and reads at most limit rows. With readOnly, the
	// database itself refuses to write, where it has a way to.
	query(ctx context.Context, readOnly bool, limit int, sql string, args ...any) (*Result, error)
	// transact runs fn in a transaction. exec returns how many rows changed.
	transact(ctx context.Context, fn func(exec func(sql string, args ...any) (int64, error)) error) error
	// script runs statements one after another on a single connection.
	script(ctx context.Context, limit int, statements []string) ([]*Result, error)
	close()
}

// DB is an open database. It is safe to use from any goroutine.
type DB struct {
	Family string // postgres, mysql or sqlite: which SQL it speaks
	Label  string // where it is, without any password
	Local  bool   // on this machine
	engine engine
}

// Family groups dialects that speak the same SQL.
func Family(dialect string) string {
	switch dialect {
	case "sqlite", "turso":
		return "sqlite"
	case "mysql", "singlestore":
		return "mysql"
	}
	return "postgres"
}

// Describe names a target without its secrets, and says whether it is local.
func Describe(t Target) (label string, local bool) {
	if path, ok := filePath(t); ok {
		if rel, err := filepath.Rel(t.Dir, path); err == nil && len(rel) < len(path) {
			return rel, true
		}
		return path, true
	}
	u, err := url.Parse(t.URL)
	if err != nil || u.Host == "" {
		return t.Dialect + " database", false // never echo a URL that could not be parsed
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return u.Host + strings.TrimSuffix(u.Path, "/"), host == "localhost" || ip != nil && ip.IsLoopback()
}

// filePath returns the SQLite file a target is, if it is one.
func filePath(t Target) (string, bool) {
	if Family(t.Dialect) != "sqlite" || remoteSQLite(t.URL) {
		return "", false
	}
	path := strings.TrimPrefix(strings.TrimPrefix(t.URL, "file:"), "//")
	path, _, _ = strings.Cut(path, "?")
	if !filepath.IsAbs(path) {
		path = filepath.Join(t.Dir, path)
	}
	return path, true
}

func remoteSQLite(raw string) bool {
	for _, scheme := range []string{"libsql://", "https://", "http://", "ws://", "wss://"} {
		if strings.HasPrefix(raw, scheme) {
			return true
		}
	}
	return false
}

// Open connects and checks that the database answers.
func Open(ctx context.Context, t Target) (*DB, error) {
	switch t.Driver {
	case "pglite", "aws-data-api":
		return nil, fmt.Errorf("the %s driver only works from JavaScript, so its rows cannot be shown here", t.Driver)
	}
	db := &DB{Family: Family(t.Dialect)}
	db.Label, db.Local = Describe(t)
	var err error
	switch db.Family {
	case "sqlite":
		if path, ok := filePath(t); ok {
			db.engine, err = openSQLite(path)
		} else {
			db.engine = openTurso(t.URL, t.Token)
		}
	case "mysql":
		db.engine, err = openMySQL(t.URL)
	default:
		db.engine, err = openPostgres(ctx, t.URL)
	}
	if err != nil {
		return nil, hideSecrets(err, t)
	}
	if _, err := db.engine.query(ctx, true, 1, "select 1"); err != nil {
		db.engine.close()
		return nil, hideSecrets(err, t)
	}
	return db, nil
}

// hideSecrets removes the URL, password and token from an error a driver made.
func hideSecrets(err error, t Target) error {
	text := err.Error()
	secrets := []string{t.URL, t.Token}
	if u, parseErr := url.Parse(t.URL); parseErr == nil && u.User != nil {
		password, _ := u.User.Password()
		secrets = append(secrets, u.User.String(), password)
	}
	for _, secret := range secrets {
		if len(secret) > 2 {
			text = strings.ReplaceAll(text, secret, "…")
		}
	}
	return errors.New(text)
}

// Close lets go of the connections.
func (db *DB) Close() { db.engine.close() }

// Query runs one statement that only reads.
func (db *DB) Query(ctx context.Context, limit int, sql string) (*Result, error) {
	statement, err := db.readable(sql)
	if err != nil {
		return nil, err
	}
	return db.engine.query(ctx, true, limit, statement)
}

// Run runs a script, changes included, and returns a result for each statement
// that worked. The statements before a failing one stay done.
func (db *DB) Run(ctx context.Context, limit int, sql string) ([]*Result, error) {
	statements := Split(sql, db.Family)
	if len(statements) == 0 {
		return nil, errors.New("there is no SQL to run")
	}
	return db.engine.script(ctx, limit, statements)
}
