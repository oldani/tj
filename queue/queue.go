package queue

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

type Job interface {
	Handle(ctx context.Context) error
}

type Options struct {
	Queue   string
	Tries   int
	Backoff []time.Duration
	Timeout time.Duration
}

const (
	DefaultQueue   = "default"
	DefaultTimeout = time.Minute
	notifyChannel  = "tj_jobs"
	maxQueueName   = 100
)

func KindOf(job Job) string {
	if k, ok := job.(interface{ Kind() string }); ok {
		return k.Kind()
	}
	t := reflect.TypeOf(job)
	if t == nil {
		panic("queue: nil job")
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() == "" {
		panic(fmt.Sprintf("queue: %v is not a named type; jobs need a name to be stored", t))
	}
	return t.Name()
}

func optionsOf(job Job) Options {
	var o Options
	if j, ok := job.(interface{ Options() Options }); ok {
		o = j.Options()
	}
	if o.Queue == "" {
		o.Queue = DefaultQueue
	}
	o.Tries = max(o.Tries, 1)
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	return o
}

func (o Options) backoff(attempt int) time.Duration {
	if len(o.Backoff) == 0 {
		return 0
	}
	return o.Backoff[min(attempt, len(o.Backoff))-1]
}

type Option func(*dispatch)

type dispatch struct {
	queue string
	delay time.Duration
}

func On(queue string) Option { return func(d *dispatch) { d.queue = queue } }

func Delay(d time.Duration) Option { return func(o *dispatch) { o.delay = d } }

func At(t time.Time) Option { return func(o *dispatch) { o.delay = time.Until(t) } }

func Dispatch(ctx context.Context, job Job, opts ...Option) (uuid.UUID, error) {
	kind, ok := core.JobsOf(ctx).Kind(reflect.TypeOf(job))
	if !ok {
		return uuid.Nil, fmt.Errorf("queue: %T is not registered; add it to app.Jobs", job)
	}
	d := dispatch{queue: optionsOf(job).Queue}
	for _, o := range opts {
		o(&d)
	}
	if d.queue == "" || len(d.queue) > maxQueueName {
		return uuid.Nil, fmt.Errorf("queue: dispatch %s: a queue name needs 1 to %d bytes, got %d", kind, maxQueueName, len(d.queue))
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return uuid.Nil, fmt.Errorf("queue: encode %s: %w", kind, err)
	}
	var id uuid.UUID
	err = core.DB(ctx).QueryRow(ctx, `WITH job AS (
			INSERT INTO jobs (queue, kind, payload, run_at) VALUES ($1, $2, $3, now() + $4::interval)
			RETURNING id, queue, run_at)
		SELECT id, CASE WHEN run_at <= now() THEN pg_notify($5, queue) END FROM job`,
		d.queue, kind, payload, max(d.delay, 0), notifyChannel).Scan(&id, nil)
	if err != nil {
		return uuid.Nil, fmt.Errorf("queue: dispatch %s: %w", kind, err)
	}
	return id, nil
}

func Retry(ctx context.Context, ids ...uuid.UUID) (int64, error) {
	return retry(ctx, false, ids)
}

func RetryAll(ctx context.Context) (int64, error) {
	return retry(ctx, true, nil)
}

func retry(ctx context.Context, all bool, ids []uuid.UUID) (int64, error) {
	return pg.Exec(ctx, `WITH f AS (
			DELETE FROM failed_jobs WHERE $1 OR id = ANY($2::uuid[])
			RETURNING id, queue, kind, payload, created_at),
		j AS (
			INSERT INTO jobs (id, queue, kind, payload, created_at)
			SELECT id, queue, kind, payload, created_at FROM f RETURNING queue)
		SELECT pg_notify($3, queue) FROM j`, all, ids, notifyChannel)
}

type Attempt struct {
	ID     uuid.UUID
	Kind   string
	Queue  string
	Number int
}

type attemptKey struct{}

func AttemptOf(ctx context.Context) (Attempt, bool) {
	a, ok := ctx.Value(attemptKey{}).(Attempt)
	return a, ok
}

func Release(delay time.Duration) error { return &releaseError{delay: delay} }

type releaseError struct{ delay time.Duration }

func (e *releaseError) Error() string { return "queue: released for " + e.delay.String() }

func Fail(err error) error {
	if err == nil {
		err = errors.New("failed")
	}
	return &failError{err: err}
}

type failError struct{ err error }

func (e *failError) Error() string { return e.err.Error() }
func (e *failError) Unwrap() error { return e.err }

type TimeoutError struct {
	Timeout time.Duration
	Err     error
}

func (e *TimeoutError) Error() string {
	return fmt.Sprintf("the job ran past its %s timeout", e.Timeout)
}

func (e *TimeoutError) Unwrap() error { return e.Err }

type PanicError struct {
	Value any
	Stack string
}

func (e *PanicError) Error() string { return fmt.Sprintf("panic: %v", e.Value) }

func (e *PanicError) Unwrap() error {
	err, _ := e.Value.(error)
	return err
}

var ErrAbandoned = errors.New("the job's last attempt never finished: its worker stopped or lost the job")
