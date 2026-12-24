package database

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	_ "modernc.org/sqlite" // registers the "sqlite" driver; written in Go, so it needs no C library
)

// sqlEngine serves the databases whose drivers plug into Go's database/sql.
type sqlEngine struct {
	family string
	// read and write are the same pool for MySQL. SQLite has a second one that
	// opened the file read-only, which no statement can undo.
	read, write *sql.DB
}

func openSQLite(path string) (engine, error) {
	// SQLite creates a missing file, which would look like an empty database.
	if info, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("there is no database file at %s yet", path)
	} else if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder, not a SQLite file", path)
	}
	open := func(mode string) (*sql.DB, error) {
		at := url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath()}
		at.RawQuery = "mode=" + mode + "&_pragma=busy_timeout(4000)&_pragma=foreign_keys(1)"
		db, err := sql.Open("sqlite", at.String())
		if err == nil {
			db.SetMaxOpenConns(4)
		}
		return db, err
	}
	read, err := open("ro")
	if err != nil {
		return nil, err
	}
	write, err := open("rw") // connects on first use, so just looking never opens it
	if err != nil {
		return nil, err
	}
	return &sqlEngine{"sqlite", read, write}, nil
}

func openMySQL(raw string) (engine, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, errors.New("the MySQL URL should look like mysql://user:password@host:3306/database")
	}
	config := mysql.NewConfig()
	config.Net, config.Addr = "tcp", u.Host
	if u.Port() == "" {
		config.Addr += ":3306"
	}
	config.User = u.User.Username()
	config.Passwd, _ = u.User.Password()
	config.DBName = strings.TrimPrefix(u.Path, "/")
	config.Timeout = 10 * time.Second
	config.InterpolateParams = true // one round trip, and every value comes back as text
	config.ClientFoundRows = true   // count rows an update matched, even if nothing in them changed
	q := u.Query()
	if mode := q.Get("sslmode") + q.Get("ssl-mode") + q.Get("ssl"); mode != "" && !slices.Contains([]string{"disable", "DISABLED", "false"}, mode) {
		config.TLSConfig = "true"
		if strings.EqualFold(mode, "require") || strings.EqualFold(mode, "required") {
			config.TLSConfig = "skip-verify" // what "require" means: encrypted, whoever is there
		}
	}
	connector, err := mysql.NewConnector(config)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(4)
	return &sqlEngine{"mysql", db, db}, nil
}

func (e *sqlEngine) close() {
	_ = e.read.Close()
	if e.write != e.read {
		_ = e.write.Close()
	}
}

func (e *sqlEngine) query(ctx context.Context, readOnly bool, limit int, query string, args ...any) (*Result, error) {
	db := e.write
	if readOnly {
		db = e.read
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly && e.family == "mysql"})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() // does nothing once committed
	started := time.Now()
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out, err := readRows(rows, limit)
	if err != nil {
		return nil, err
	}
	out.Took = time.Since(started)
	return out, tx.Commit()
}

func readRows(rows *sql.Rows, limit int) (*Result, error) {
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	out := &Result{Affected: -1}
	for _, t := range types {
		out.Columns = append(out.Columns, Column{Name: t.Name(), Type: strings.ToLower(t.DatabaseTypeName())})
	}
	cells := make([]any, len(types))
	into := make([]any, len(types)) // Scan wants pointers to where values go
	for i := range cells {
		into[i] = &cells[i]
	}
	for rows.Next() {
		if len(out.Rows) == limit {
			out.More = true
			break
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		row := make([]Value, len(cells))
		for i, cell := range cells {
			row[i] = textOf(cell, out.Columns[i].Type)
		}
		out.Rows = append(out.Rows, row)
	}
	return out, rows.Err()
}

func textOf(v any, kind string) Value {
	switch v := v.(type) {
	case nil:
		return Value{Null: true}
	case string:
		return Value{Text: v}
	case int64:
		return Value{Text: strconv.FormatInt(v, 10)}
	case float64:
		return Value{Text: strconv.FormatFloat(v, 'g', -1, 64)}
	case float32:
		return Value{Text: strconv.FormatFloat(float64(v), 'g', -1, 32)}
	case []byte:
		// MySQL's driver returns text as bytes too, so the column's type decides.
		if !strings.Contains(kind, "blob") && !strings.Contains(kind, "binary") && kind != "bit" && kind != "geometry" && kind != "" && utf8.Valid(v) {
			return Value{Text: string(v)}
		}
		return binary(v)
	case time.Time:
		return Value{Text: v.Format("2006-01-02 15:04:05.999999999Z07:00")}
	}
	return Value{Text: fmt.Sprint(v)}
}

func binary(v []byte) Value {
	const most = 32
	if len(v) <= most {
		return Value{Text: "0x" + hex.EncodeToString(v), Binary: true}
	}
	return Value{Text: fmt.Sprintf("0x%s… (%d bytes)", hex.EncodeToString(v[:most]), len(v)), Binary: true}
}

func (e *sqlEngine) transact(ctx context.Context, fn func(func(string, ...any) (int64, error)) error) error {
	tx, err := e.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = fn(func(query string, args ...any) (int64, error) {
		done, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		return done.RowsAffected()
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (e *sqlEngine) script(ctx context.Context, limit int, statements []string) ([]*Result, error) {
	// One connection for all of it, so that BEGIN and COMMIT in a script belong together.
	conn, err := e.write.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	// Do not hand a connection with an open transaction back to the pool.
	defer conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
	var out []*Result
	for _, statement := range statements {
		started := time.Now()
		var result *Result
		if returnsRows(statement, e.family) {
			var rows *sql.Rows
			if rows, err = conn.QueryContext(ctx, statement); err == nil {
				result, err = readRows(rows, limit)
			}
		} else {
			var done sql.Result
			if done, err = conn.ExecContext(ctx, statement); err == nil {
				result = &Result{}
				result.Affected, _ = done.RowsAffected()
			}
		}
		if err != nil {
			return out, scriptError(err, len(out), len(statements))
		}
		result.Took = time.Since(started)
		out = append(out, result)
	}
	return out, nil
}

func scriptError(err error, done, total int) error {
	if total == 1 {
		return err
	}
	return fmt.Errorf("statement %d of %d: %w", done+1, total, err)
}

func returnsRows(statement, family string) bool {
	w := words(statement, family)
	return slices.Contains(readers, w[0]) || slices.Contains(w, "returning")
}
