package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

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

type WorkOptions struct {
	Queues  []string
	Workers int
}

type row struct {
	ID        uuid.UUID
	Lease     uuid.UUID
	Queue     string
	Job       string
	Payload   []byte
	Attempts  int
	CreatedAt time.Time
}

type worker struct {
	WorkOptions
	base   context.Context
	jobCtx context.Context
	stop   context.CancelCauseFunc
	log    *slog.Logger
	jobs   *Registry
	wg     sync.WaitGroup
	done   chan struct{}

	mu     sync.Mutex
	active map[uuid.UUID]context.CancelCauseFunc
}

var (
	errShutdown  = errors.New("queue: the worker shut down before the job finished")
	errLeaseLost = errors.New("queue: another worker took over the job")
)

func newWorker(ctx context.Context, opts WorkOptions) *worker {
	opts.Workers = max(opts.Workers, 1)
	base := context.WithoutCancel(ctx)
	w := &worker{
		WorkOptions: opts,
		base:        base,
		log:         core.Logger(ctx),
		jobs:        RegistryOf(ctx),
		done:        make(chan struct{}, 1),
		active:      map[uuid.UUID]context.CancelCauseFunc{},
	}
	w.jobCtx, w.stop = context.WithCancelCause(base)
	return w
}

func Work(ctx context.Context, opts WorkOptions) error {
	w := newWorker(ctx, opts)
	wake := make(chan struct{}, 1)
	var bg sync.WaitGroup
	defer bg.Wait()
	bg.Go(func() { w.listen(ctx, wake) })
	if s := w.jobs.Schedule(); len(s) > 0 {
		bg.Go(func() { runSchedule(ctx, w.log, s) })
	}
	return w.run(ctx, func() error { return w.loop(ctx, wake) })
}

func WorkOnce(ctx context.Context, opts WorkOptions) error {
	w := newWorker(ctx, opts)
	return w.run(ctx, func() error { return w.rounds(ctx) })
}

func (w *worker) run(ctx context.Context, work func() error) error {
	defer w.stop(nil)
	heartbeatCtx, stopHeartbeat := context.WithCancel(w.base)
	var hb sync.WaitGroup
	hb.Go(func() { w.heartbeat(heartbeatCtx) })
	err := work()
	w.drain(core.From(ctx).ShutdownTimeout)
	stopHeartbeat()
	hb.Wait()
	return err
}

func (w *worker) rounds(ctx context.Context) error {
	for ctx.Err() == nil {
		rows, err := w.claim(w.Workers)
		for _, r := range rows {
			w.start(r)
		}
		if err != nil {
			return fmt.Errorf("queue: claim jobs: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		for w.running() > 0 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-w.done:
			}
		}
	}
	return nil
}

func (w *worker) loop(ctx context.Context, wake <-chan struct{}) error {
	failures := 0
	for ctx.Err() == nil {
		if free := w.Workers - w.running(); free > 0 {
			rows, err := w.claim(free)
			for _, r := range rows {
				w.start(r)
			}
			if err != nil {
				failures++
				wait := min(poll<<min(failures, 4), maxRetryWait)
				w.log.WarnContext(ctx, "queue: claim jobs", "err", err, "retry_in", wait.String())
				sleep(ctx, wait)
				continue
			}
			failures = 0
			if len(rows) == free {
				continue
			}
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
		SELECT id FROM tj_jobs WHERE queue = $1 AND run_at <= now()
		ORDER BY run_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
	UPDATE tj_jobs SET attempts = tj_jobs.attempts + 1, run_at = now() + $3::interval, lease = gen_random_uuid()
	FROM next WHERE tj_jobs.id = next.id
	RETURNING tj_jobs.id, tj_jobs.lease, tj_jobs.queue, tj_jobs.job, tj_jobs.payload, tj_jobs.attempts, tj_jobs.created_at`
	claimAnySQL = `WITH next AS (
		SELECT id FROM tj_jobs WHERE run_at <= now()
		ORDER BY run_at, id LIMIT $1 FOR UPDATE SKIP LOCKED)
	UPDATE tj_jobs SET attempts = tj_jobs.attempts + 1, run_at = now() + $2::interval, lease = gen_random_uuid()
	FROM next WHERE tj_jobs.id = next.id
	RETURNING tj_jobs.id, tj_jobs.lease, tj_jobs.queue, tj_jobs.job, tj_jobs.payload, tj_jobs.attempts, tj_jobs.created_at`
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
	log := w.log.With("job", r.Job, "job_id", r.ID.String(), "queue", r.Queue, "attempt", r.Attempts)
	d, args, err := w.decode(r)
	if err != nil {
		w.fail(r, nil, err, log)
		return
	}
	if r.Attempts > d.opts.Tries {
		w.fail(r, d, ErrAbandoned, log)
		return
	}

	jctx := core.WithLogger(ctx, log)
	jctx = context.WithValue(jctx, attemptKey{}, attemptOf(r))
	tctx, cancel := context.WithTimeout(jctx, d.opts.Timeout)
	err = handle(tctx, func(ctx context.Context) error { return d.handle(ctx, args) })
	if err != nil && errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		err = &TimeoutError{Timeout: d.opts.Timeout, Err: err}
	}
	cancel()
	took := slog.String("duration", time.Since(start).String())

	var release *releaseError
	var fail *failError
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errLeaseLost):
		log.Warn("job lost", "err", cause, took)
	case err == nil:
		if w.finish(log, r) {
			log.Info("job done", took)
		}
	case errors.Is(cause, errShutdown):
		if w.reschedule(log, r, `run_at = now(), attempts = attempts - 1`) {
			log.Warn("job interrupted; released for another worker", took)
		}
	case errors.As(err, &release):
		if w.reschedule(log, r, `run_at = now() + $3::interval, attempts = attempts - 1`, max(release.delay, 0)) {
			log.Info("job released", "delay", release.delay.String(), took)
		}
	case errors.As(err, &fail) || r.Attempts >= d.opts.Tries:
		w.fail(r, d, err, log, took)
	default:
		wait := d.opts.backoff(r.Attempts)
		if w.reschedule(log, r, `run_at = now() + $3::interval, last_error = $4`, wait, err.Error()) {
			log.Warn("job will retry", errAttrs(err, "retry_in", wait.String(), took)...)
		}
	}
}

func attemptOf(r row) Attempt {
	return Attempt{ID: r.ID, Job: r.Job, Queue: r.Queue, Number: r.Attempts}
}

func handle(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &PanicError{Value: p, Stack: string(debug.Stack())}
		}
	}()
	return fn(ctx)
}

func (w *worker) decode(r row) (*Def, any, error) {
	d, ok := w.jobs.lookup(r.Job)
	if !ok {
		return nil, nil, fmt.Errorf("queue: no job named %q is registered with app.Jobs", r.Job)
	}
	args, err := d.decode(r.Payload)
	return d, args, err
}

const claimed = `id = $1 AND lease = $2`

func (w *worker) finish(log *slog.Logger, r row) bool {
	return w.settle(log, r, `DELETE FROM tj_jobs WHERE `+claimed)
}

func (w *worker) reschedule(log *slog.Logger, r row, set string, args ...any) bool {
	return w.settle(log, r, `UPDATE tj_jobs SET `+set+`, lease = NULL WHERE `+claimed, args...)
}

func (w *worker) moveToFailed(log *slog.Logger, r row, err error) bool {
	return w.settle(log, r, `WITH j AS (DELETE FROM tj_jobs WHERE `+claimed+`
			RETURNING id, queue, job, payload, attempts, created_at)
		INSERT INTO tj_failed_jobs (id, queue, job, payload, attempts, error, created_at)
		SELECT id, queue, job, payload, attempts, $3, created_at FROM j`, err.Error())
}

func (w *worker) settle(log *slog.Logger, r row, sql string, args ...any) bool {
	ctx, cancel := context.WithTimeout(w.base, settleTimeout)
	defer cancel()
	n, err := pg.Exec(ctx, sql, append([]any{r.ID, r.Lease}, args...)...)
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

func (w *worker) fail(r row, d *Def, err error, log *slog.Logger, attrs ...any) {
	var fail *failError
	if errors.As(err, &fail) {
		err = fail.err
	}
	if !w.moveToFailed(log, r, err) {
		return
	}
	log.Error("job failed", errAttrs(err, attrs...)...)
	if d == nil || d.onFail == nil {
		return
	}
	args, derr := d.decode(r.Payload)
	if derr != nil {
		return
	}
	ctx := context.WithValue(core.WithLogger(w.base, log), attemptKey{}, attemptOf(r))
	ctx, cancel := context.WithTimeout(ctx, d.opts.Timeout)
	defer cancel()
	if ferr := handle(ctx, func(ctx context.Context) error { return d.onFail(ctx, args, err) }); ferr != nil {
		log.Error("job OnFail", errAttrs(ferr)...)
	}
}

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
	return pg.Select[uuid.UUID](ctx, `UPDATE tj_jobs SET run_at = now() + $2::interval
		WHERE lease = ANY($1::uuid[]) RETURNING lease`, leases, lease)
}

func (w *worker) listen(ctx context.Context, wake chan<- struct{}) {
	failures := 0
	for ctx.Err() == nil {
		sub, err := pg.Listen[string](ctx, notifyChannel)
		if errors.Is(err, pg.ErrListenerClosed) || ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			wait := min(5*time.Second<<min(failures-1, 4), time.Minute)
			w.log.Warn("queue: listen for new jobs; polling until it reconnects", "err", err, "retry_in", wait.String())
			sleep(ctx, wait)
			continue
		}
		failures = 0
		signal(wake)
		for queue := range sub.C {
			if len(w.Queues) == 0 || slices.Contains(w.Queues, queue) {
				signal(wake)
			}
		}
		if err := sub.Err(); err != nil && !errors.Is(err, pg.ErrListenerClosed) {
			w.log.Warn("queue: stopped listening for new jobs; listening again", "err", err)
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
