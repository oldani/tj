package queue

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/internal/jobs"
)

type Options = jobs.Options

const (
	DefaultQueue   = jobs.DefaultQueue
	DefaultTimeout = jobs.DefaultTimeout
)

type Definition = jobs.Definition

type def = jobs.Def

type Job[A any] struct{ *def }

func Define[A any](name string, handle func(ctx context.Context, args A) error, opts ...Options) *Job[A] {
	if handle == nil {
		panic(fmt.Sprintf("queue: Define(%q): nil handler", name))
	}
	if len(opts) > 1 {
		panic(fmt.Sprintf("queue: Define(%q): pass at most one Options", name))
	}
	var o Options
	if len(opts) == 1 {
		o = opts[0]
	}
	d, err := jobs.NewDef(name, o,
		func(payload []byte) (any, error) {
			a := new(A)
			if err := json.Unmarshal(payload, a); err != nil {
				return nil, fmt.Errorf("queue: decode %s: %w", name, err)
			}
			return a, nil
		},
		func(ctx context.Context, args any) error { return handle(ctx, *args.(*A)) })
	if err != nil {
		panic(fmt.Sprintf("queue: Define(%q): %v", name, err))
	}
	return &Job[A]{d}
}

func (j *Job[A]) OnFail(fn func(ctx context.Context, args A, err error) error) *Job[A] {
	return &Job[A]{jobs.WithOnFail(j.def, func(ctx context.Context, args any, err error) error {
		return fn(ctx, *args.(*A), err)
	})}
}

type DispatchOption func(*dispatchOptions)

type dispatchOptions struct {
	queue *string
	delay time.Duration
}

func On(queue string) DispatchOption { return func(o *dispatchOptions) { o.queue = &queue } }

func Delay(d time.Duration) DispatchOption { return func(o *dispatchOptions) { o.delay = d } }

func At(t time.Time) DispatchOption { return func(o *dispatchOptions) { o.delay = time.Until(t) } }

func (j *Job[A]) Dispatch(ctx context.Context, args A, opts ...DispatchOption) (uuid.UUID, error) {
	var o dispatchOptions
	for _, opt := range opts {
		opt(&o)
	}
	payload, err := json.Marshal(args)
	if err != nil {
		return uuid.Nil, fmt.Errorf("queue: encode %s: %w", j.Name(), err)
	}
	return jobs.Dispatch(ctx, j, o.queue, payload, o.delay)
}

type Periodic = jobs.Periodic

func (j *Job[A]) Every(d time.Duration, args A) *Periodic { return jobs.Every(j, d, args) }

func (j *Job[A]) Cron(spec string, args A) *Periodic { return jobs.Cron(j, spec, args) }

type Attempt = jobs.Attempt

func AttemptOf(ctx context.Context) (Attempt, bool) { return jobs.AttemptOf(ctx) }

func Log(ctx context.Context) *slog.Logger { return core.Logger(ctx) }

func Release(delay time.Duration) error { return jobs.Release(delay) }

func Fail(err error) error { return jobs.Fail(err) }

type (
	TimeoutError = jobs.TimeoutError
	PanicError   = jobs.PanicError
)

var ErrAbandoned = jobs.ErrAbandoned
