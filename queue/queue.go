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
	payload, err := json.Marshal(job)
	if err != nil {
		return uuid.Nil, fmt.Errorf("queue: encode %s: %w", kind, err)
	}
	id, err := pg.Get[uuid.UUID](ctx, `INSERT INTO jobs (queue, kind, payload, run_at)
		VALUES ($1, $2, $3, now() + $4::interval) RETURNING id`, d.queue, kind, payload, max(d.delay, 0))
	if err != nil {
		return uuid.Nil, fmt.Errorf("queue: dispatch %s: %w", kind, err)
	}
	if d.delay <= 0 {
		if _, err := pg.Exec(ctx, `SELECT pg_notify($1, $2)`, notifyChannel, d.queue); err != nil {
			return uuid.Nil, fmt.Errorf("queue: dispatch %s: %w", kind, err)
		}
	}
	return id, nil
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
