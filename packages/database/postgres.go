package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// postgresEngine talks to pgx directly rather than through database/sql, because
// that way Postgres sends every value as text.
type postgresEngine struct{ pool *pgxpool.Pool }

func openPostgres(ctx context.Context, raw string) (engine, error) {
	config, err := pgxpool.ParseConfig(raw)
	if err != nil {
		return nil, errors.New("the Postgres URL should look like postgresql://user:password@host:5432/database")
	}
	config.MaxConns = 4
	config.ConnConfig.ConnectTimeout = 10 * time.Second
	// Named prepared statements break behind a pooler such as PgBouncer or Supabase's.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	return &postgresEngine{pool}, nil
}

func (e *postgresEngine) close() { e.pool.Close() }

func (e *postgresEngine) query(ctx context.Context, readOnly bool, limit int, sql string, args ...any) (*Result, error) {
	options := pgx.TxOptions{}
	if readOnly {
		options.AccessMode = pgx.ReadOnly
	}
	tx, err := e.pool.BeginTx(ctx, options)
	if err != nil {
		return nil, clearError(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	out, err := readPostgres(ctx, tx, limit, sql, args...)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

// querier is what a transaction and a plain connection have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func readPostgres(ctx context.Context, q querier, limit int, sql string, args ...any) (*Result, error) {
	started := time.Now()
	rows, err := q.Query(ctx, sql, append([]any{pgx.QueryResultFormats{pgx.TextFormatCode}}, args...)...)
	if err != nil {
		return nil, clearError(err)
	}
	defer rows.Close()
	out := &Result{}
	for _, f := range rows.FieldDescriptions() {
		kind := "" // a type the driver does not know, such as an enum
		if t, ok := rows.Conn().TypeMap().TypeForOID(f.DataTypeOID); ok {
			kind = t.Name
		}
		out.Columns = append(out.Columns, Column{Name: f.Name, Type: kind})
	}
	for rows.Next() {
		if len(out.Rows) == limit {
			out.More = true
			break
		}
		raw := rows.RawValues()
		row := make([]Value, len(raw))
		for i, cell := range raw {
			switch {
			case cell == nil:
				row[i].Null = true
			case out.Columns[i].Type == "bytea" && len(cell) > 66:
				row[i] = Value{Text: fmt.Sprintf("%s… (%d bytes)", cell[:66], len(cell)/2-1), Binary: true}
			default:
				row[i].Text = string(cell) // copies: pgx reuses the buffer for the next row
			}
		}
		out.Rows = append(out.Rows, row)
	}
	rows.Close() // the number of changed rows is only known after this
	if err := rows.Err(); err != nil {
		return nil, clearError(err)
	}
	out.Affected = rows.CommandTag().RowsAffected()
	out.Took = time.Since(started)
	return out, nil
}

// clearError keeps what Postgres said, with its detail, and drops the driver's framing.
func clearError(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	text := pg.Message
	for _, extra := range []string{pg.Detail, pg.Hint} {
		if extra != "" {
			text += ". " + strings.TrimSuffix(extra, ".")
		}
	}
	return errors.New(text)
}

func (e *postgresEngine) transact(ctx context.Context, fn func(func(string, ...any) (int64, error)) error) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return clearError(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	err = fn(func(sql string, args ...any) (int64, error) {
		done, err := tx.Exec(ctx, sql, args...)
		if err != nil {
			return 0, clearError(err)
		}
		return done.RowsAffected(), nil
	})
	if err != nil {
		return err
	}
	return clearCommit(tx.Commit(ctx))
}

func clearCommit(err error) error {
	if err == nil {
		return nil // a deferred constraint can still fail here
	}
	return clearError(err)
}

func (e *postgresEngine) script(ctx context.Context, limit int, statements []string) ([]*Result, error) {
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return nil, clearError(err)
	}
	defer conn.Release() // pgx throws the connection away if a transaction is still open on it
	var out []*Result
	for _, statement := range statements {
		result, err := readPostgres(ctx, conn, limit, statement)
		if err != nil {
			return out, scriptError(err, len(out), len(statements))
		}
		out = append(out, result)
	}
	return out, nil
}
