package jobs

import (
	"context"
	"fmt"
	"iter"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj/pg"
)

type FailedJob struct {
	ID       uuid.UUID
	Queue    string
	Job      string
	Attempts int
	Error    string
	FailedAt time.Time
}

func Failed(ctx context.Context) iter.Seq2[FailedJob, error] {
	return pg.Rows[FailedJob](ctx, `SELECT id, queue, job, attempts, error, failed_at
		FROM tj_failed_jobs ORDER BY failed_at DESC, id DESC`)
}

func Retry(ctx context.Context, ids ...uuid.UUID) (int64, error) {
	return retry(ctx, false, ids)
}

func RetryAll(ctx context.Context) (int64, error) {
	return retry(ctx, true, nil)
}

func retry(ctx context.Context, all bool, ids []uuid.UUID) (int64, error) {
	return pg.Exec(ctx, `WITH f AS (
			DELETE FROM tj_failed_jobs WHERE $1 OR id = ANY($2::uuid[])
			RETURNING id, queue, job, payload, created_at),
		j AS (
			INSERT INTO tj_jobs (id, queue, job, payload, created_at)
			SELECT id, queue, job, payload, created_at FROM f RETURNING queue)
		SELECT pg_notify($3, queue) FROM j`, all, ids, notifyChannel)
}

func Forget(ctx context.Context, ids ...uuid.UUID) (int64, error) {
	return pg.Exec(ctx, `DELETE FROM tj_failed_jobs WHERE id = ANY($1::uuid[])`, ids)
}

func ForgetOlder(ctx context.Context, age time.Duration) (int64, error) {
	if age <= 0 {
		return 0, fmt.Errorf("queue: forget jobs older than %s: the age must be positive", age)
	}
	return pg.Exec(ctx, `DELETE FROM tj_failed_jobs WHERE failed_at <= now() - $1::interval`, age)
}

func ForgetAll(ctx context.Context) (int64, error) {
	return pg.Exec(ctx, `DELETE FROM tj_failed_jobs`)
}

func Clear(ctx context.Context, queue string) (int64, error) {
	return pg.Exec(ctx, `DELETE FROM tj_jobs WHERE queue = $1 AND (lease IS NULL OR run_at <= now())`, queue)
}
