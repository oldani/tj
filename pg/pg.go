package pg

import (
	"context"
	"database/sql"
	"encoding/json/v2"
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

var ErrNoRows = pgx.ErrNoRows

type NamedArgs = pgx.NamedArgs

type TxOptions = pgx.TxOptions

const (
	ReadCommitted  = pgx.ReadCommitted
	RepeatableRead = pgx.RepeatableRead
	Serializable   = pgx.Serializable
	ReadOnly       = pgx.ReadOnly
)

func Get[T any](ctx context.Context, query string, args ...any) (T, error) {
	rows, err := core.DB(ctx).Query(ctx, query, args...)
	if err != nil {
		var zero T
		return zero, err
	}
	return pgx.CollectOneRow(rows, rowTo[T]())
}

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

func Exec(ctx context.Context, query string, args ...any) (int64, error) {
	tag, err := core.DB(ctx).Exec(ctx, query, args...)
	return tag.RowsAffected(), err
}

func Tx(ctx context.Context, fn func(ctx context.Context) error) error {
	return TxWith(ctx, TxOptions{}, fn)
}

func TxWith(ctx context.Context, opts TxOptions, fn func(ctx context.Context) error) (err error) {
	var tx pgx.Tx
	switch db := core.DB(ctx).(type) {
	case *pgxpool.Pool:
		tx, err = db.BeginTx(ctx, opts)
	default:
		if opts != (TxOptions{}) {
			return errors.New("pg: transaction options apply only to the outermost transaction")
		}
		tx, err = db.Begin(ctx)
	}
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

func Notify(ctx context.Context, channel string, payload any) error {
	text, err := encodePayload(payload)
	if err != nil {
		return err
	}
	_, err = core.DB(ctx).Exec(ctx, `SELECT pg_notify($1, $2)`, channel, text)
	return err
}

func encodePayload(payload any) (string, error) {
	if v := reflect.ValueOf(payload); v.Kind() == reflect.String {
		return v.String(), nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("pg: encode notification: %w", err)
	}
	return string(b), nil
}

func Pool(ctx context.Context) *pgxpool.Pool { return core.Pool(ctx) }

func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func IsSerializationFailure(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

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

func rowTo[T any]() pgx.RowToFunc[T] {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Struct && t != timeType && !reflect.PointerTo(t).Implements(scannerType) {
		return pgx.RowToStructByName[T]
	}
	return pgx.RowTo[T]
}
