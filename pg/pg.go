// Package pg is a thin layer over pgx. The pool (or the current transaction)
// travels on the context, so queries take any context derived from a tj
// request or command.
//
//	user, err := pg.Get[User](c, `SELECT * FROM users WHERE id = $1`, id)
//
// Struct results are matched by column name: CreatedAt ↔ created_at.
// Scalar types (int, string, uuid.UUID, time.Time, …) read the first column.
package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oldani/tj/internal/core"
)

// ErrNoRows is returned by [Get] when the query returns no rows.
var ErrNoRows = pgx.ErrNoRows

// NamedArgs can be passed as the only argument to use @name placeholders.
type NamedArgs = pgx.NamedArgs

// Get returns the first row of the query. It returns [ErrNoRows] when there is none.
func Get[T any](ctx context.Context, query string, args ...any) (T, error) {
	rows, err := core.DB(ctx).Query(ctx, query, args...)
	if err != nil {
		var zero T
		return zero, err
	}
	return pgx.CollectOneRow(rows, rowTo[T]())
}

// Select returns all rows. An empty result is a non-nil empty slice.
func Select[T any](ctx context.Context, query string, args ...any) ([]T, error) {
	rows, err := core.DB(ctx).Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, rowTo[T]())
	if out == nil && err == nil {
		out = []T{}
	}
	return out, err
}

// Rows streams the rows of a query. Stop early by breaking out of the loop.
//
//	for u, err := range pg.Rows[User](c, `SELECT * FROM users`) { … }
func Rows[T any](ctx context.Context, query string, args ...any) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		rows, err := core.DB(ctx).Query(ctx, query, args...)
		if err != nil {
			yield(zero, err)
			return
		}
		defer rows.Close()
		scan := rowTo[T]()
		for rows.Next() {
			v, err := scan(rows)
			if !yield(v, err) || err != nil {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(zero, err)
		}
	}
}

// Exec runs a statement and returns the number of rows affected.
func Exec(ctx context.Context, query string, args ...any) (int64, error) {
	tag, err := core.DB(ctx).Exec(ctx, query, args...)
	return tag.RowsAffected(), err
}

// Tx runs fn in a transaction. Queries made with the context given to fn use
// the transaction. It commits when fn returns nil and rolls back when fn
// returns an error or panics. Nested calls use savepoints.
func Tx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	tx, err := core.DB(ctx).Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err = fn(core.WithTx(ctx, tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Pool returns the pgx pool on the context, for anything this package doesn't cover.
func Pool(ctx context.Context) *pgxpool.Pool { return core.Pool(ctx) }

// IsUniqueViolation reports whether err is a unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Connect opens a pool. Connections are made lazily.
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}

var (
	scannerType = reflect.TypeFor[sql.Scanner]()
	timeType    = reflect.TypeFor[time.Time]()
)

// rowTo picks struct-by-name scanning for plain structs and single-column
// scanning for everything else.
func rowTo[T any]() pgx.RowToFunc[T] {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Struct && t != timeType && !reflect.PointerTo(t).Implements(scannerType) {
		return pgx.RowToStructByName[T]
	}
	return pgx.RowTo[T]
}
