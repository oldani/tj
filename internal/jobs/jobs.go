package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/oldani/tj/internal/core"
)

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
	maxName        = 100
)

func (o Options) withDefaults() Options {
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

type Definition interface {
	Name() string
	definition() *Def
}

type Def struct {
	name   string
	opts   Options
	decode func(payload []byte) (any, error)
	handle func(ctx context.Context, args any) error
	onFail func(ctx context.Context, args any, err error) error
}

func NewDef(name string, o Options, decode func([]byte) (any, error), handle func(context.Context, any) error) (*Def, error) {
	if err := CheckName("job", name); err != nil {
		return nil, err
	}
	o = o.withDefaults()
	if err := CheckName("queue", o.Queue); err != nil {
		return nil, err
	}
	return &Def{name: name, opts: o, decode: decode, handle: handle}, nil
}

func WithOnFail(d *Def, fn func(ctx context.Context, args any, err error) error) *Def {
	cp := *d
	cp.onFail = fn
	return &cp
}

func (d *Def) Name() string { return d.name }

func (d *Def) definition() *Def { return d }

func CheckName(what, name string) error {
	if name == "" || len(name) > maxName {
		return fmt.Errorf("a %s name needs 1 to %d bytes, got %d", what, maxName, len(name))
	}
	if what == "job" && strings.ContainsFunc(name, unicode.IsSpace) {
		return errors.New("a job name cannot contain spaces")
	}
	return nil
}

type Registry struct {
	defs     map[string]Definition
	schedule []*Periodic
}

func NewRegistry() *Registry { return &Registry{defs: map[string]Definition{}} }

func (r *Registry) Add(d Definition) error {
	if prev, ok := r.defs[d.Name()]; ok {
		if prev == d {
			return nil
		}
		return fmt.Errorf("two jobs are named %q", d.Name())
	}
	r.defs[d.Name()] = d
	return nil
}

func (r *Registry) AddSchedule(p *Periodic) error {
	for _, prev := range r.schedule {
		if prev.String() == p.String() {
			return fmt.Errorf("%s is scheduled twice", p)
		}
	}
	if err := r.Add(p.job); err != nil {
		return err
	}
	r.schedule = append(r.schedule, p)
	return nil
}

func (r *Registry) Has(d Definition) bool { return r.defs[d.Name()] == d }

func (r *Registry) Len() int { return len(r.defs) }

func (r *Registry) Schedule() []*Periodic { return r.schedule }

func (r *Registry) lookup(name string) (*Def, bool) {
	d, ok := r.defs[name]
	if !ok {
		return nil, false
	}
	return d.definition(), true
}

type registryKey struct{}

func WithRegistry(ctx context.Context, r *Registry) context.Context {
	return context.WithValue(ctx, registryKey{}, r)
}

func RegistryOf(ctx context.Context) *Registry {
	if r, ok := ctx.Value(registryKey{}).(*Registry); ok {
		return r
	}
	return NewRegistry()
}

func Dispatch(ctx context.Context, d Definition, on *string, payload []byte, delay time.Duration) (uuid.UUID, error) {
	if !RegistryOf(ctx).Has(d) {
		return uuid.Nil, fmt.Errorf("queue: %s is not registered; add it to app.Jobs", d.Name())
	}
	queue := d.definition().opts.Queue
	if on != nil {
		queue = *on
	}
	if err := CheckName("queue", queue); err != nil {
		return uuid.Nil, fmt.Errorf("queue: dispatch %s: %w", d.Name(), err)
	}
	return insert(ctx, d.Name(), queue, payload, delay)
}

func insert(ctx context.Context, name, queue string, payload []byte, delay time.Duration) (uuid.UUID, error) {
	var id uuid.UUID
	err := core.DB(ctx).QueryRow(ctx, `WITH j AS (
			INSERT INTO jobs (queue, job, payload, run_at) VALUES ($1, $2, $3, now() + $4::interval)
			RETURNING id, queue, run_at)
		SELECT id, CASE WHEN run_at <= now() THEN pg_notify($5, queue) END FROM j`,
		queue, name, payload, max(delay, 0), notifyChannel).Scan(&id, nil)
	if err != nil {
		return uuid.Nil, fmt.Errorf("queue: dispatch %s: %w", name, err)
	}
	return id, nil
}

type Attempt struct {
	ID     uuid.UUID
	Job    string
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
