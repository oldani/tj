package integration_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/queue"
	"github.com/oldani/tj/tjtest"
)

var testJobs = []queue.Job{record{}, flaky{}, doomed{}, panicky{}, waiting{}, slow{}, blocking{}, &pointerJob{}, renamed{}, parent{}}

var testSchedule = []*queue.Periodic{queue.Cron("0 3 * * *", tick{}), queue.Every(time.Hour, record{Name: "hourly"})}

func note(ctx context.Context, name string) error {
	_, err := pg.Exec(ctx, `INSERT INTO events (name) VALUES ($1)`, name)
	return err
}

type record struct{ Name string }

func (j record) Handle(ctx context.Context) error { return note(ctx, j.Name) }

type flaky struct{ Name string }

func (flaky) Options() queue.Options { return queue.Options{Tries: 3} }

func (j flaky) Handle(ctx context.Context) error {
	if a, _ := queue.AttemptOf(ctx); a.Number < 3 {
		return errors.New("not yet")
	}
	return note(ctx, j.Name)
}

var errDoomed = errors.New("doomed")

type doomed struct{ Name string }

func (doomed) Options() queue.Options { return queue.Options{Tries: 2, Queue: "doom"} }

func (doomed) Handle(context.Context) error { return errDoomed }

func (j doomed) Failed(ctx context.Context, err error) error {
	return note(ctx, j.Name+" failed: "+err.Error())
}

type panicky struct{}

func (panicky) Handle(context.Context) error { panic("kaboom") }

type waiting struct{}

func (waiting) Handle(context.Context) error { return queue.Release(time.Hour) }

type slow struct{}

func (slow) Options() queue.Options { return queue.Options{Timeout: 50 * time.Millisecond} }

func (slow) Handle(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

type blocking struct{}

func (blocking) Handle(ctx context.Context) error {
	_ = note(context.WithoutCancel(ctx), "started")
	<-ctx.Done()
	return ctx.Err()
}

type pointerJob struct{ Name string }

func (j *pointerJob) Handle(ctx context.Context) error { return note(ctx, "pointer "+j.Name) }

type renamed struct{}

func (renamed) Kind() string { return "jobs.renamed" }

func (renamed) Handle(ctx context.Context) error { return note(ctx, "renamed") }

type parent struct{ N int }

func (j parent) Handle(ctx context.Context) error {
	_, err := queue.Dispatch(ctx, record{Name: fmt.Sprint("child ", j.N)})
	return err
}

type tick struct{}

func (tick) Handle(ctx context.Context) error { return note(ctx, "tick") }

func newQueueTest(t *testing.T, configure ...func(*tj.Settings)) *tjtest.T {
	t.Helper()
	tt := tjtest.New(t, configure...)
	tt.Exec(`CREATE TABLE events (id serial PRIMARY KEY, name text NOT NULL)`)
	return tt
}

func events(tt *tjtest.T) []string {
	tt.Helper()
	return tjtest.Get[[]string](tt, `SELECT coalesce(array_agg(name ORDER BY id), '{}') FROM events`)
}

func assertEvents(tt *tjtest.T, want ...string) {
	tt.Helper()
	if got := events(tt); strings.Join(got, "|") != strings.Join(want, "|") {
		tt.Fatalf("events = %q, want %q", got, want)
	}
}

func dispatch(tt *tjtest.T, job queue.Job, opts ...queue.Option) uuid.UUID {
	tt.Helper()
	id, err := queue.Dispatch(tt.Ctx, job, opts...)
	if err != nil {
		tt.Fatalf("dispatch: %v", err)
	}
	return id
}

func TestJobsRunInOrder(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, record{Name: "a"})
	dispatch(tt, &pointerJob{Name: "b"})
	dispatch(tt, renamed{})
	dispatch(tt, record{Name: "later"}, queue.Delay(time.Hour))

	tt.AssertQueued[record](func(j record) bool { return j.Name == "later" })
	tt.AssertNotQueued[record](func(j record) bool { return j.Name == "nope" })
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM jobs WHERE kind = 'jobs.renamed'`); n != 1 {
		t.Fatalf("%d jobs.renamed rows", n)
	}

	tt.RunJobs().AssertNothingReported()
	assertEvents(tt, "a", "pointer b", "renamed")
	if q := tt.Queued[record](); len(q) != 1 || q[0].Name != "later" {
		t.Fatalf("queued = %+v, want only the delayed job", q)
	}
}

func TestDispatchJoinsTheTransaction(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	errRollback := errors.New("rollback")
	err := pg.Tx(tt.Ctx, func(ctx context.Context) error {
		if _, err := queue.Dispatch(ctx, record{Name: "rolled back"}); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	tt.AssertNotQueued[record]()

	if _, err := queue.Dispatch(tt.Ctx, unregistered{}); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("dispatching an unregistered job: %v", err)
	}
	for _, name := range []string{"", strings.Repeat("q", 8100)} {
		if _, err := queue.Dispatch(tt.Ctx, record{Name: "bad queue"}, queue.On(name)); err == nil {
			t.Fatalf("dispatching to a %d-byte queue name succeeded", len(name))
		}
	}
	tt.AssertNotQueued[record]()
}

func TestOneShotWorkerRunsChildJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	for n := range 40 {
		dispatch(tt, parent{N: n})
	}
	if err := queue.Work(tt.Ctx, queue.Worker{Concurrency: 8, StopWhenEmpty: true}); err != nil {
		t.Fatal(err)
	}
	if got := len(events(tt)); got != 40 {
		t.Fatalf("%d children ran, want 40", got)
	}
	tt.AssertNotQueued[record]()
}

func TestOneShotWorkerReportsClaimErrors(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	tt.Exec(`DROP TABLE jobs`)
	start := time.Now()
	tt.Command("queue", "work", "--stop-when-empty").AssertExitCode(1)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the worker took %s to give up", took)
	}
	tt.AssertReportedWhere(func(err error) bool { return strings.Contains(err.Error(), "queue: claim jobs") })
}

type unregistered struct{}

func (unregistered) Handle(context.Context) error { return nil }

func TestRetriesThenSucceeds(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, flaky{Name: "third time"})
	tt.RunJobs().AssertNothingReported()
	assertEvents(tt, "third time")
}

func TestFailedJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, doomed{Name: "d"})
	dispatch(tt, panicky{})
	tt.RunJobs()

	tt.AssertReported(errDoomed)
	tt.AssertReportedWhere(func(err *queue.PanicError) bool { return err.Value == "kaboom" && err.Stack != "" })
	assertEvents(tt, "d failed: doomed")
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM jobs`); n != 0 {
		t.Fatalf("%d jobs left", n)
	}
	if got := tjtest.Get[int](tt, `SELECT attempts FROM failed_jobs WHERE id = $1`, id); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}

	tt.Command("queue", "failed").AssertSuccessful().
		AssertOutputContains(id.String()).
		AssertOutputContains("doom").
		AssertOutputContains("panic: kaboom")
	tt.Command("queue", "retry", id.String()).AssertSuccessful().AssertErrorOutputContains("queued 1 jobs again")
	if got := tjtest.Get[int](tt, `SELECT attempts FROM jobs WHERE id = $1`, id); got != 0 {
		t.Fatalf("retried attempts = %d, want 0", got)
	}
	tt.Command("queue", "retry", id.String()).AssertFailed()
	tt.Command("queue", "retry", "nope").AssertExitCode(2)
	tt.Command("queue", "clear", "doom").AssertSuccessful().AssertErrorOutputContains("deleted 1 jobs from doom")

	tt.Command("queue", "flush", "--hours", "1").AssertSuccessful().AssertErrorOutputContains("deleted 0 failed jobs")
	tt.Command("queue", "retry", "all").AssertSuccessful().AssertErrorOutputContains("queued 1 jobs again")
	tt.RunJobs()
	tt.Command("queue", "flush").AssertSuccessful().AssertErrorOutputContains("deleted 1 failed jobs")
}

func TestReleaseAndTimeout(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, waiting{})
	dispatch(tt, slow{})
	tt.RunJobs()

	if got := tjtest.Get[int](tt, `SELECT attempts FROM jobs WHERE id = $1 AND run_at > now() + interval '59 minutes'`, id); got != 0 {
		t.Fatalf("released job attempts = %d, want 0", got)
	}
	tt.AssertReportedWhere(func(err *queue.TimeoutError) bool { return err.Timeout == 50*time.Millisecond })
}

func TestAbandonedJobsFail(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, record{Name: "crashed"})
	tt.Exec(`UPDATE jobs SET attempts = 1 WHERE id = $1`, id)
	tt.RunJobs()
	tt.AssertReported(queue.ErrAbandoned)
	assertEvents(tt)
}

func TestQueuePriority(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, record{Name: "default"})
	dispatch(tt, record{Name: "low"}, queue.On("low"))
	dispatch(tt, record{Name: "high"}, queue.On("high"))
	tt.Command("queue", "work", "--queue", "high,default", "--stop-when-empty").AssertSuccessful()
	assertEvents(tt, "high", "default")
	tt.AssertQueued[record](func(j record) bool { return j.Name == "low" })
}

func TestWorkerWakesOnDispatch(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	ctx, cancel := context.WithCancel(tt.Ctx)
	var wg sync.WaitGroup
	wg.Go(func() { _ = queue.Work(ctx, queue.Worker{}) })
	defer func() { cancel(); wg.Wait() }()

	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	dispatch(tt, record{Name: "fast"})
	for len(events(tt)) == 0 {
		if time.Since(start) > 1500*time.Millisecond {
			t.Fatal("the worker did not wake for the new job before its next poll")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestShutdownReleasesRunningJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t, func(s *tj.Settings) { s.ShutdownTimeout = 100 * time.Millisecond })
	id := dispatch(tt, blocking{})
	ctx, cancel := context.WithCancel(tt.Ctx)
	done := make(chan error, 1)
	go func() { done <- queue.Work(ctx, queue.Worker{}) }()
	for len(events(tt)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not stop")
	}
	if got := tjtest.Get[int](tt, `SELECT attempts FROM jobs WHERE id = $1 AND run_at <= now()`, id); got != 0 {
		t.Fatalf("attempts = %d, want the interrupted attempt given back", got)
	}
	tt.AssertNothingReported()
}

func TestScheduleQueuesEachRunOnce(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	every := []*queue.Periodic{queue.Every(time.Second, tick{})}
	ctx, cancel := context.WithTimeout(tt.Ctx, 2500*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { _ = queue.Work(ctx, queue.Worker{Schedule: every}) })
	}
	wg.Wait()

	ticks := len(events(tt))
	if ticks < 1 || ticks > 3 {
		t.Fatalf("%d ticks in 2.5s from three workers, want 1-3", ticks)
	}
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM job_schedules WHERE name = 'tick every 1s' AND last_run_at IS NOT NULL`); n != 1 {
		t.Fatalf("job_schedules rows = %d", n)
	}
	tt.AssertNothingReported()
}

func TestScheduleList(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	tt.Command("schedule", "list").AssertSuccessful().
		AssertOutputContains("never").
		AssertOutputContains("tick 0 3 * * *").
		AssertOutputContains(`record every 1h0m0s {"Name":"hourly"}`)
}
