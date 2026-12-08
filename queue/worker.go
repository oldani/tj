package queue

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
)

const (
	lease         = time.Minute
	heartbeat     = 15 * time.Second
	poll          = 2 * time.Second
	maxRetryWait  = 30 * time.Second
	settleTimeout = 10 * time.Second
)

type Worker struct {
	Queues        []string
	Concurrency   int
	Schedule      []*Periodic
	StopWhenEmpty bool
}

type row struct {
	ID        uuid.UUID
	Lease     uuid.UUID
	Queue     string
	Kind      string
	Payload   []byte
	Attempts  int
	CreatedAt time.Time
}

type worker struct {
	Worker
	base   context.Context
	jobCtx context.Context
	stop   context.CancelCauseFunc
	log    *slog.Logger
	jobs   *core.Jobs
	wg     sync.WaitGroup
	done   chan struct{}

	mu     sync.Mutex
	active map[uuid.UUID]context.CancelCauseFunc
}

var afterClaim = func() {}

var (
	errShutdown  = errors.New("queue: the worker shut down before the job finished")
	errLeaseLost = errors.New("queue: another worker took over the job")
)

func newWorker(ctx context.Context, opts Worker) *worker {
	opts.Concurrency = max(opts.Concurrency, 1)
	base := context.WithoutCancel(ctx)
	w := &worker{
		Worker: opts,
		base:   base,
		log:    core.Logger(ctx),
		jobs:   core.JobsOf(ctx),
		done:   make(chan struct{}, 1),
		active: map[uuid.UUID]context.CancelCauseFunc{},
	}
	w.jobCtx, w.stop = context.WithCancelCause(base)
	return w
}

func Work(ctx context.Context, opts Worker) error {
	w := newWorker(ctx, opts)
	defer w.stop(nil)

	bgCtx, stopBg := context.WithCancel(w.base)
	var bg sync.WaitGroup
	bg.Go(func() { w.heartbeat(bgCtx) })
	wake := make(chan struct{}, 1)
	if !w.StopWhenEmpty {
		bg.Go(func() { w.listen(ctx, wake) })
		if len(w.Schedule) > 0 {
			bg.Go(func() { runSchedule(ctx, w.log, w.Schedule) })
		}
	}

	err := w.loop(ctx, wake)
	w.drain(core.From(ctx).ShutdownTimeout)
	stopBg()
	bg.Wait()
	return err
}

func (w *worker) loop(ctx context.Context, wake <-chan struct{}) error {
	failures := 0
	for ctx.Err() == nil {
		claimed := 0
		idle := w.running() == 0
		if free := w.Concurrency - w.running(); free > 0 {
			rows, err := w.claim(free)
			for _, r := range rows {
				w.start(r)
			}
			claimed = len(rows)
			afterClaim()
			if err != nil && w.StopWhenEmpty {
				return fmt.Errorf("queue: claim jobs: %w", err)
			}
			if err != nil {
				failures++
				wait := min(poll<<min(failures, 4), maxRetryWait)
				w.log.WarnContext(ctx, "queue: claim jobs", "err", err, "retry_in", wait.String())
				sleep(ctx, wait)
				continue
			}
			failures = 0
			if claimed == free {
				continue
			}
		}
		if w.StopWhenEmpty && idle && claimed == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-w.done:
		case <-time.After(poll):
		}
	}
	return nil
}

func (w *worker) drain(grace time.Duration) {
	if n := w.running(); n > 0 {
		w.log.Info("queue: waiting for running jobs", "jobs", n, "timeout", grace.String())
		timer := time.NewTimer(grace)
		defer timer.Stop()
		for w.running() > 0 {
			select {
			case <-w.done:
			case <-timer.C:
				w.stop(errShutdown)
				w.wg.Wait()
				return
			}
		}
	}
	w.wg.Wait()
}

func (w *worker) running() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.active)
}

const (
	claimSQL = `WITH next AS (
		SELECT id FROM jobs WHERE queue = $1 AND run_at <= now()
		ORDER BY run_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
	UPDATE jobs SET attempts = jobs.attempts + 1, run_at = now() + $3::interval, lease = gen_random_uuid()
	FROM next WHERE jobs.id = next.id
	RETURNING jobs.id, jobs.lease, jobs.queue, jobs.kind, jobs.payload, jobs.attempts, jobs.created_at`
	claimAnySQL = `WITH next AS (
		SELECT id FROM jobs WHERE run_at <= now()
		ORDER BY run_at, id LIMIT $1 FOR UPDATE SKIP LOCKED)
	UPDATE jobs SET attempts = jobs.attempts + 1, run_at = now() + $2::interval, lease = gen_random_uuid()
	FROM next WHERE jobs.id = next.id
	RETURNING jobs.id, jobs.lease, jobs.queue, jobs.kind, jobs.payload, jobs.attempts, jobs.created_at`
)

func (w *worker) claim(n int) ([]row, error) {
	ctx, cancel := context.WithTimeout(w.base, settleTimeout)
	defer cancel()
	if len(w.Queues) == 0 {
		return pg.Select[row](ctx, claimAnySQL, n, lease)
	}
	var out []row
	for _, q := range w.Queues {
		rows, err := pg.Select[row](ctx, claimSQL, q, n-len(out), lease)
		out = append(out, rows...)
		if err != nil || len(out) == n {
			return out, err
		}
	}
	return out, nil
}

func (w *worker) start(r row) {
	ctx, cancel := context.WithCancelCause(w.jobCtx)
	w.mu.Lock()
	w.active[r.Lease] = cancel
	w.mu.Unlock()
	w.wg.Go(func() {
		defer func() {
			w.mu.Lock()
			delete(w.active, r.Lease)
			w.mu.Unlock()
			cancel(nil)
			signal(w.done)
		}()
		w.process(ctx, r)
	})
}

func (w *worker) process(ctx context.Context, r row) {
	start := time.Now()
	log := w.log.With("job", r.Kind, "job_id", r.ID.String(), "queue", r.Queue, "attempt", r.Attempts)
	job, err := w.decode(r)
	if err != nil {
		w.fail(r, nil, err, log)
		return
	}
	opts := optionsOf(job)
	if r.Attempts > opts.Tries {
		w.fail(r, job, ErrAbandoned, log)
		return
	}

	jctx := core.WithLogger(ctx, log)
	jctx = context.WithValue(jctx, attemptKey{}, Attempt{ID: r.ID, Kind: r.Kind, Queue: r.Queue, Number: r.Attempts})
	tctx, cancel := context.WithTimeout(jctx, opts.Timeout)
	err = handle(tctx, job)
	if err != nil && errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		err = &TimeoutError{Timeout: opts.Timeout, Err: err}
	}
	cancel()
	took := slog.String("duration", time.Since(start).String())

	var release *releaseError
	var fail *failError
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errLeaseLost):
		log.Warn("job lost", "err", cause, took)
	case err == nil:
		if w.settle(log, `DELETE FROM jobs WHERE id = $1 AND lease = $2`, r.ID, r.Lease) {
			log.Info("job done", took)
		}
	case errors.Is(cause, errShutdown):
		if w.settle(log, `UPDATE jobs SET run_at = now(), attempts = attempts - 1, lease = NULL
			WHERE id = $1 AND lease = $2`, r.ID, r.Lease) {
			log.Warn("job interrupted; released for another worker", took)
		}
	case errors.As(err, &release):
		if w.settle(log, `UPDATE jobs SET run_at = now() + $3::interval, attempts = attempts - 1, lease = NULL
			WHERE id = $1 AND lease = $2`, r.ID, r.Lease, max(release.delay, 0)) {
			log.Info("job released", "delay", release.delay.String(), took)
		}
	case errors.As(err, &fail) || r.Attempts >= opts.Tries:
		w.fail(r, job, err, log, took)
	default:
		wait := opts.backoff(r.Attempts)
		if w.settle(log, `UPDATE jobs SET run_at = now() + $3::interval, last_error = $4, lease = NULL
			WHERE id = $1 AND lease = $2`, r.ID, r.Lease, wait, err.Error()) {
			log.Warn("job will retry", errAttrs(err, "retry_in", wait.String(), took)...)
		}
	}
}

func handle(ctx context.Context, job Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &PanicError{Value: p, Stack: string(debug.Stack())}
		}
	}()
	return job.Handle(ctx)
}

func (w *worker) decode(r row) (Job, error) {
	t, ok := w.jobs.Type(r.Kind)
	if !ok {
		return nil, fmt.Errorf("queue: no job of kind %q is registered with app.Jobs", r.Kind)
	}
	return decode(t, r.Payload)
}

func decode(t reflect.Type, payload []byte) (Job, error) {
	if t.Kind() == reflect.Pointer {
		v := reflect.New(t.Elem())
		if err := json.Unmarshal(payload, v.Interface()); err != nil {
			return nil, fmt.Errorf("queue: decode %v: %w", t, err)
		}
		return v.Interface().(Job), nil
	}
	v := reflect.New(t)
	if err := json.Unmarshal(payload, v.Interface()); err != nil {
		return nil, fmt.Errorf("queue: decode %v: %w", t, err)
	}
	return v.Elem().Interface().(Job), nil
}

func (w *worker) settle(log *slog.Logger, sql string, args ...any) bool {
	ctx, cancel := context.WithTimeout(w.base, settleTimeout)
	defer cancel()
	n, err := pg.Exec(ctx, sql, args...)
	switch {
	case err != nil:
		log.Error("queue: save the job's result", "err", err)
		return false
	case n == 0:
		log.Warn("job lost", "err", errLeaseLost)
		return false
	}
	return true
}

func (w *worker) fail(r row, job Job, err error, log *slog.Logger, attrs ...any) {
	var fail *failError
	if errors.As(err, &fail) {
		err = fail.err
	}
	if !w.settle(log, `WITH j AS (DELETE FROM jobs WHERE id = $1 AND lease = $2
			RETURNING id, queue, kind, payload, attempts, created_at)
		INSERT INTO failed_jobs (id, queue, kind, payload, attempts, error, created_at)
		SELECT id, queue, kind, payload, attempts, $3, created_at FROM j`, r.ID, r.Lease, err.Error()) {
		return
	}
	log.Error("job failed", errAttrs(err, attrs...)...)
	if job == nil {
		return
	}
	fresh, derr := w.decode(r)
	if derr != nil {
		return
	}
	if f, ok := fresh.(interface {
		Failed(ctx context.Context, err error) error
	}); ok {
		ctx, cancel := context.WithTimeout(core.WithLogger(w.base, log), optionsOf(fresh).Timeout)
		defer cancel()
		if ferr := handle(ctx, failedFunc(func(ctx context.Context) error { return f.Failed(ctx, err) })); ferr != nil {
			log.Error("job Failed method", errAttrs(ferr)...)
		}
	}
}

type failedFunc func(ctx context.Context) error

func (f failedFunc) Handle(ctx context.Context) error { return f(ctx) }

func errAttrs(err error, attrs ...any) []any {
	out := append([]any{"err", err}, attrs...)
	if p, ok := errors.AsType[*PanicError](err); ok {
		out = append(out, "stack", p.Stack)
	}
	return out
}

func (w *worker) heartbeat(ctx context.Context) {
	t := time.NewTicker(heartbeat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		w.mu.Lock()
		leases := make([]uuid.UUID, 0, len(w.active))
		for l := range w.active {
			leases = append(leases, l)
		}
		w.mu.Unlock()
		if len(leases) == 0 {
			continue
		}
		kept, err := w.renew(leases)
		if err != nil {
			w.log.Warn("queue: renew leases", "err", err)
			continue
		}
		w.mu.Lock()
		for _, l := range leases {
			if cancel, ok := w.active[l]; ok && !slices.Contains(kept, l) {
				cancel(errLeaseLost)
			}
		}
		w.mu.Unlock()
	}
}

func (w *worker) renew(leases []uuid.UUID) ([]uuid.UUID, error) {
	ctx, cancel := context.WithTimeout(w.base, settleTimeout)
	defer cancel()
	return pg.Select[uuid.UUID](ctx, `UPDATE jobs SET run_at = now() + $2::interval
		WHERE lease = ANY($1::uuid[]) RETURNING lease`, leases, lease)
}

func (w *worker) listen(ctx context.Context, wake chan<- struct{}) {
	failures := 0
	for ctx.Err() == nil {
		listened, err := w.listenOnce(ctx, wake)
		if ctx.Err() != nil {
			return
		}
		if listened {
			failures = 0
		}
		failures++
		wait := min(5*time.Second<<min(failures-1, 4), time.Minute)
		w.log.Warn("queue: listen for new jobs; polling until it reconnects", "err", err, "retry_in", wait.String())
		sleep(ctx, wait)
	}
}

func (w *worker) listenOnce(ctx context.Context, wake chan<- struct{}) (bool, error) {
	conn, err := pgx.ConnectConfig(ctx, core.Pool(ctx).Config().ConnConfig.Copy())
	if err != nil {
		return false, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+notifyChannel); err != nil {
		return false, err
	}
	signal(wake)
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return true, err
		}
		if len(w.Queues) == 0 || slices.Contains(w.Queues, n.Payload) {
			signal(wake)
		}
	}
}

func signal(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
