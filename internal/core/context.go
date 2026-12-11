package core

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type (
	settingsKey struct{}
	poolKey     struct{}
	txKey       struct{}
	diskKey     struct{}
	servicesKey struct{}
	loggerKey   struct{}
	userKey     struct{}
	drainingKey struct{}
)

func WithSettings(ctx context.Context, app Provider) context.Context {
	return context.WithValue(ctx, settingsKey{}, app)
}

func AppSettings(ctx context.Context) Provider {
	p, _ := ctx.Value(settingsKey{}).(Provider)
	if p == nil {
		panic("tj: no settings on the context; is this context derived from a tj request or command?")
	}
	return p
}

func From(ctx context.Context) *Settings { return AppSettings(ctx).TJ() }

type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

func WithPool(ctx context.Context, p *pgxpool.Pool) context.Context {
	return context.WithValue(ctx, poolKey{}, p)
}

func Pool(ctx context.Context) *pgxpool.Pool {
	p, _ := ctx.Value(poolKey{}).(*pgxpool.Pool)
	if p == nil {
		panic("tj: no database pool on the context")
	}
	return p
}

func WithTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

func DB(ctx context.Context) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return Pool(ctx)
}

func WithDisk(ctx context.Context, d any) context.Context {
	return context.WithValue(ctx, diskKey{}, d)
}

func Disk(ctx context.Context) any { return ctx.Value(diskKey{}) }

func WithServices(ctx context.Context, s any) context.Context {
	return context.WithValue(ctx, servicesKey{}, s)
}

func Services(ctx context.Context) any { return ctx.Value(servicesKey{}) }

func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, l)
}

func Logger(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

func WithDraining(ctx, draining context.Context) context.Context {
	return context.WithValue(ctx, drainingKey{}, draining)
}

func Draining(ctx context.Context) context.Context {
	d, _ := ctx.Value(drainingKey{}).(context.Context)
	return d
}

func WithUserID(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, userKey{}, id)
}

func UserID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(userKey{}).(uuid.UUID)
	return id, ok
}
