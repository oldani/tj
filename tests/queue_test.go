package tests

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
	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/queue"
	"github.com/oldani/tj/tjtest"
)

var testJobs = []queue.Definition{record, flaky, doomed, panicky, waiting, slow, blocking, pointer, parent, anything, *byValue, plain, backingOff}

var testSchedule = []*queue.Periodic{tick.Cron("0 3 * * *", struct{}{}), record.Every(time.Hour, named{Name: "hourly"})}

func note(ctx context.Context, name string) error {
	_, err := pg.Exec(ctx, `INSERT INTO events (name) VALUES ($1)`, name)
	return err
}

type named struct{ Name string }

var errDoomed = errors.New("doomed")

var (
	record = queue.Define("record", func(ctx context.Context, a named) error { return note(ctx, a.Name) })

	flaky = queue.Define("flaky", func(ctx context.Context, a named) error {
		if at, _ := queue.AttemptOf(ctx); at.Number < 3 {
			return errors.New("not yet")
		}
		return note(ctx, a.Name)
	}, queue.Options{Tries: 3})

	doomed = queue.Define("doomed", func(context.Context, named) error { return errDoomed },
		queue.Options{Tries: 2, Queue: "doom"}).
		OnFail(func(ctx context.Context, a named, err error) error {
			at, _ := queue.AttemptOf(ctx)
			return note(ctx, fmt.Sprintf("%s failed after %d: %v", a.Name, at.Number, err))
		})

	panicky = queue.Define("panicky", func(context.Context, struct{}) error { panic("kaboom") })

	waiting = queue.Define("waiting", func(context.Context, struct{}) error { return queue.Release(time.Hour) })

	slow = queue.Define("slow", func(ctx context.Context, _ struct{}) error {
		<-ctx.Done()
		return ctx.Err()
	}, queue.Options{Timeout: 50 * time.Millisecond})

	blocking = queue.Define("blocking", func(ctx context.Context, _ struct{}) error {
		tj.Log(ctx).Info("blocking")
		_ = note(context.WithoutCancel(ctx), "started")
		<-ctx.Done()
		return ctx.Err()
	})

	pointer = queue.Define("pointer", func(ctx context.Context, a *named) error { return note(ctx, "pointer "+a.Name) })

	parent = queue.Define("parent", func(ctx context.Context, a struct{ N int }) error {
		_, err := record.Dispatch(ctx, named{Name: fmt.Sprint("child ", a.N)})
		return err
	})

	tick = queue.Define("tick", func(ctx context.Context, _ struct{}) error { return note(ctx, "tick") })

	anything = queue.Define("anything", func(ctx context.Context, a any) error {
		if a == nil {
			return queue.Fail(errors.New("nil args"))
		}
		return note(ctx, fmt.Sprint(a))
	}).OnFail(func(ctx context.Context, a any, err error) error {
		return note(ctx, fmt.Sprintf("failed %v: %v", a, err))
	})

	unregistered = queue.Define("unregistered", func(context.Context, struct{}) error { return nil })

	byValue = queue.Define("by-value", func(ctx context.Context, a named) error { return note(ctx, "by value "+a.Name) })

	plain = queue.Define("plain", func(context.Context, named) error { return errDoomed })
	_     = plain.OnFail(func(ctx context.Context, a named, _ error) error { return note(ctx, "hooked "+a.Name) })

	backingOff = queue.Define("backing-off", func(context.Context, struct{}) error { return errDoomed },
		queue.Options{Tries: 4, Backoff: []time.Duration{0, 10 * time.Minute}})
)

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

func dispatch[A any](tt *tjtest.T, job *queue.Job[A], args A, opts ...queue.DispatchOption) uuid.UUID {
	tt.Helper()
	id, err := job.Dispatch(tt.Ctx, args, opts...)
	if err != nil {
		tt.Fatalf("dispatch: %v", err)
	}
	return id
}

func TestJobsRunInOrder(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, record, named{Name: "a"})
	dispatch(tt, pointer, &named{Name: "b"})
	dispatch(tt, record, named{Name: "later"}, queue.Delay(time.Hour))

	tt.AssertQueued(record, func(a named) bool { return a.Name == "later" })
	tt.AssertNotQueued(record, func(a named) bool { return a.Name == "nope" })
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM tj_jobs WHERE job = 'record'`); n != 2 {
		t.Fatalf("%d record rows", n)
	}

	tt.RunJobs().AssertNothingReported()
	assertEvents(tt, "a", "pointer b")
	if q := tt.Queued(record); len(q) != 1 || q[0].Name != "later" {
		t.Fatalf("queued = %+v, want only the delayed job", q)
	}
}

func TestDispatchJoinsTheTransaction(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	errRollback := errors.New("rollback")
	err := pg.Tx(tt.Ctx, func(ctx context.Context) error {
		if _, err := record.Dispatch(ctx, named{Name: "rolled back"}); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	tt.AssertNotQueued(record)

	if _, err := unregistered.Dispatch(tt.Ctx, struct{}{}); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("dispatching an unregistered job: %v", err)
	}
	for _, name := range []string{"", strings.Repeat("q", 8100)} {
		if _, err := record.Dispatch(tt.Ctx, named{Name: "bad queue"}, queue.On(name)); err == nil {
			t.Fatalf("dispatching to a %d-byte queue name succeeded", len(name))
		}
	}
	tt.AssertNotQueued(record)
}

func TestOneShotWorkerRunsChildJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	for n := range 40 {
		dispatch(tt, parent, struct{ N int }{N: n})
	}
	tt.Command("queue", "work", "--once", "--workers", "8").AssertSuccessful()
	if got := len(events(tt)); got != 40 {
		t.Fatalf("%d children ran, want 40", got)
	}
	tt.AssertNotQueued(record)
}

func TestOneShotWorkerReportsClaimErrors(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	tt.Exec(`DROP TABLE tj_jobs`)
	start := time.Now()
	tt.Command("queue", "work", "--once").AssertExitCode(1)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the worker took %s to give up", took)
	}
	tt.AssertReportedWhere(func(err error) bool { return strings.Contains(err.Error(), "queue: claim jobs") })
}

func TestNullArgsReachTheHandlerAndOnFail(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, anything, nil)
	dispatch(tt, anything, any("x"))
	tt.RunJobs()
	tt.AssertReportedWhere(func(err error) bool { return err.Error() == "nil args" })
	assertEvents(tt, "failed <nil>: nil args", "x")
}

func TestRetriesThenSucceeds(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, flaky, named{Name: "third time"})
	tt.RunJobs().AssertNothingReported()
	assertEvents(tt, "third time")
}

func TestFailedJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, doomed, named{Name: "d"})
	dispatch(tt, panicky, struct{}{})
	tt.RunJobs()

	tt.AssertReported(errDoomed)
	tt.AssertReportedWhere(func(err *queue.PanicError) bool { return err.Value == "kaboom" && err.Stack != "" })
	assertEvents(tt, "d failed after 2: doomed")
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM tj_jobs`); n != 0 {
		t.Fatalf("%d jobs left", n)
	}
	if got := tjtest.Get[int](tt, `SELECT attempts FROM tj_failed_jobs WHERE id = $1`, id); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
	if got := tjtest.Get[int](tt, `SELECT attempts FROM tj_failed_jobs WHERE job = 'panicky'`); got != 1 {
		t.Fatalf("panicky attempts = %d, want 1 by default", got)
	}

	tt.Command("queue", "failed").AssertSuccessful().
		AssertOutputContains(id.String()).
		AssertOutputContains("doom").
		AssertOutputContains("panic: kaboom")
	tt.Command("queue", "retry", id.String()).AssertSuccessful().AssertErrorOutputContains("queued 1 jobs again")
	if got := tjtest.Get[int](tt, `SELECT attempts FROM tj_jobs WHERE id = $1`, id); got != 0 {
		t.Fatalf("retried attempts = %d, want 0", got)
	}
	tt.Command("queue", "retry", id.String()).AssertFailed()
	tt.Command("queue", "retry", "nope").AssertExitCode(2)
	tt.Command("queue", "clear", "doom").AssertSuccessful().AssertErrorOutputContains("deleted 1 jobs from doom")

	for _, args := range [][]string{{}, {"--all", id.String()}, {"--all", "--older-than", "1h"}} {
		tt.Command(append([]string{"queue", "forget"}, args...)...).AssertExitCode(2)
	}
	tt.Command("queue", "forget", "--older-than", "1h").AssertSuccessful().AssertErrorOutputContains("deleted 0 failed jobs")
	before := tjtest.Get[int](tt, `SELECT count(*) FROM tj_failed_jobs`)
	for _, age := range []string{"--older-than=-1h", "--older-than=0s"} {
		tt.Command("queue", "forget", age).AssertExitCode(2)
	}
	if after := tjtest.Get[int](tt, `SELECT count(*) FROM tj_failed_jobs`); before == 0 || after != before {
		t.Fatalf("failed jobs %d → %d after rejected --older-than", before, after)
	}
	tt.Command("queue", "retry", "all").AssertSuccessful().AssertErrorOutputContains("queued 1 jobs again")
	tt.RunJobs()
	failed := tjtest.Get[[]uuid.UUID](tt, `SELECT array_agg(id) FROM tj_failed_jobs`)
	if len(failed) != 1 {
		t.Fatalf("%d failed jobs, want the panicky one", len(failed))
	}
	tt.Command("queue", "forget", failed[0].String(), uuid.NewString()).AssertFailed().AssertErrorOutputContains("deleted 1 failed jobs")
	dispatch(tt, panicky, struct{}{})
	tt.RunJobs()
	tt.Command("queue", "forget", "--all").AssertSuccessful().AssertErrorOutputContains("deleted 1 failed jobs")
}

func TestClearLeavesRunningJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	running := dispatch(tt, record, named{Name: "running"}, queue.On("busy"))
	abandoned := dispatch(tt, record, named{Name: "abandoned"}, queue.On("busy"))
	dispatch(tt, record, named{Name: "waiting"}, queue.On("busy"))
	tt.Exec(`UPDATE tj_jobs SET lease = gen_random_uuid(), run_at = now() + interval '1 minute' WHERE id = $1`, running)
	tt.Exec(`UPDATE tj_jobs SET lease = gen_random_uuid(), run_at = now() - interval '1 minute' WHERE id = $1`, abandoned)

	tt.Command("queue", "clear", "busy").AssertSuccessful().AssertErrorOutputContains("deleted 2 jobs from busy")
	if ids := tjtest.Get[[]uuid.UUID](tt, `SELECT array_agg(id) FROM tj_jobs`); len(ids) != 1 || ids[0] != running {
		t.Fatalf("jobs left = %v, want only the running one", ids)
	}
}

func TestReleaseAndTimeout(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, waiting, struct{}{})
	dispatch(tt, slow, struct{}{})
	tt.RunJobs()

	if got := tjtest.Get[int](tt, `SELECT attempts FROM tj_jobs WHERE id = $1 AND run_at > now() + interval '59 minutes'`, id); got != 0 {
		t.Fatalf("released job attempts = %d, want 0", got)
	}
	tt.AssertReportedWhere(func(err *queue.TimeoutError) bool { return err.Timeout == 50*time.Millisecond })
}

func TestAbandonedJobsFail(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, record, named{Name: "crashed"})
	tt.Exec(`UPDATE tj_jobs SET attempts = 1 WHERE id = $1`, id)
	tt.RunJobs()
	tt.AssertReported(queue.ErrAbandoned)
	assertEvents(tt)
}

func TestQueuePriority(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, record, named{Name: "default"})
	dispatch(tt, record, named{Name: "low"}, queue.On("low"))
	dispatch(tt, record, named{Name: "high"}, queue.On("high"))
	tt.Command("queue", "work", "--queues", "high,default", "--once").AssertSuccessful()
	assertEvents(tt, "high", "default")
	tt.AssertQueued(record, func(a named) bool { return a.Name == "low" })
}

func TestWorkerWakesOnDispatch(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	ctx, cancel := context.WithCancel(tt.Ctx)
	var wg sync.WaitGroup
	wg.Go(func() { _ = jobs.Work(ctx, jobs.WorkOptions{}) })
	defer func() { cancel(); wg.Wait() }()

	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	dispatch(tt, record, named{Name: "fast"})
	for len(events(tt)) == 0 {
		if time.Since(start) > 1500*time.Millisecond {
			t.Fatal("the worker did not wake for the new job before its next poll")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkerListensAgainAfterTheConnectionDrops(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	ctx, cancel := context.WithCancel(tt.Ctx)
	var wg sync.WaitGroup
	wg.Go(func() { _ = jobs.Work(ctx, jobs.WorkOptions{}) })
	defer func() { cancel(); wg.Wait() }()

	time.Sleep(300 * time.Millisecond)
	old := terminateListener(tt)
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if pids := listenerPIDs(tt); len(pids) == 1 && pids[0] != old {
			break
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("the worker did not listen again after its connection dropped")
		}
	}
	start := time.Now()
	dispatch(tt, record, named{Name: "fast"})
	for len(events(tt)) == 0 {
		if time.Since(start) > 1500*time.Millisecond {
			t.Fatal("the worker did not wake for the new job after listening again")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestShutdownReleasesRunningJobs(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t, func(s *tj.Settings) { s.ShutdownTimeout = 100 * time.Millisecond })
	id := dispatch(tt, blocking, struct{}{})
	ctx, cancel := context.WithCancel(tt.Ctx)
	done := make(chan error, 1)
	go func() { done <- jobs.Work(ctx, jobs.WorkOptions{}) }()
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
	if got := tjtest.Get[int](tt, `SELECT attempts FROM tj_jobs WHERE id = $1 AND run_at <= now()`, id); got != 0 {
		t.Fatalf("attempts = %d, want the interrupted attempt given back", got)
	}
	tt.AssertNothingReported()
}

func TestScheduleQueuesEachRunOnce(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	reg := jobs.NewRegistry()
	if err := reg.AddSchedule(tick.Every(time.Second, struct{}{})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(jobs.WithRegistry(tt.Ctx, reg), 2500*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { _ = jobs.Work(ctx, jobs.WorkOptions{}) })
	}
	wg.Wait()

	ticks := len(events(tt))
	if ticks < 1 || ticks > 3 {
		t.Fatalf("%d ticks in 2.5s from three workers, want 1-3", ticks)
	}
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM tj_job_schedules WHERE name = 'tick every 1s' AND last_run_at IS NOT NULL`); n != 1 {
		t.Fatalf("tj_job_schedules rows = %d", n)
	}
	tt.AssertNothingReported()
}

func TestScheduleList(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	tt.Command("queue", "schedule").AssertSuccessful().
		AssertOutputContains("never").
		AssertOutputContains("tick 0 3 * * *").
		AssertOutputContains(`record every 1h0m0s {"Name":"hourly"}`)
}

func TestOnFailCopyLeavesTheOriginalAlone(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, plain, named{Name: "p"})
	tt.RunJobs()
	tt.AssertReported(errDoomed)
	assertEvents(tt)
}

func TestScheduledAndValueJobsAreRegistered(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	dispatch(tt, tick, struct{}{})
	dispatch(tt, byValue, named{Name: "v"})
	tt.RunJobs().AssertNothingReported()
	assertEvents(tt, "tick", "by value v")
}

func TestBackoffRepeatsTheLastDelay(t *testing.T) {
	t.Parallel()
	tt := newQueueTest(t)
	id := dispatch(tt, backingOff, struct{}{})
	retryIn := func(attempts int, low, high string) {
		tt.Helper()
		if !tjtest.Get[bool](tt, `SELECT EXISTS (SELECT FROM tj_jobs WHERE id = $1 AND attempts = $2 AND run_at BETWEEN now() + $3::interval AND now() + $4::interval)`,
			id, attempts, low, high) {
			tt.Fatalf("want attempt %d to retry in %s-%s, got %s", attempts, low, high, tjtest.Get[string](tt,
				`SELECT coalesce((SELECT attempts || ' attempts, retry in ' || (run_at - now()) FROM tj_jobs WHERE id = $1), 'no retry left')`, id))
		}
	}
	tt.RunJobs()
	retryIn(2, "9 minutes", "10 minutes")
	tt.Exec(`UPDATE tj_jobs SET run_at = now() WHERE id = $1`, id)
	tt.RunJobs()
	retryIn(3, "9 minutes", "10 minutes")
}
