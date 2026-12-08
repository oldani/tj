package queue_test

import (
	"context"
	"errors"
	"flag"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj"
	"github.com/oldani/tj/queue"
	"github.com/oldani/tj/tjtest"
)

type settings struct{ tj.Settings }

type failing struct{}

func (failing) Options() queue.Options {
	return queue.Options{Tries: 2, Backoff: []time.Duration{10 * time.Minute}}
}

func (failing) Handle(context.Context) error { return errors.New("not yet") }

var gate, finished chan struct{}

type gated struct{}

func (gated) Handle(ctx context.Context) error {
	<-gate
	_, err := queue.Dispatch(ctx, child{})
	close(finished)
	return err
}

type child struct{}

func (child) Handle(context.Context) error { return nil }

type releasing struct{}

func (releasing) Handle(context.Context) error { return queue.Release(0) }

func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run())
	}
	tjtest.Main(m, func() *tj.App {
		return tj.New(func(tj.Mode) settings { return settings{tj.Defaults()} }).
			Migrations(os.DirFS("../cmd/tj/template/db/migrations")).
			Jobs(failing{}, releasing{}, gated{}, child{})
	})
}

func claimOne(tt *tjtest.T, w queue.TestWorker) queue.Claim {
	tt.Helper()
	claims, err := w.Claim(1)
	if err != nil || len(claims) != 1 {
		tt.Fatalf("claim: %v (%d claims)", err, len(claims))
	}
	return claims[0]
}

func renew(tt *tjtest.T, w queue.TestWorker, lease uuid.UUID) []uuid.UUID {
	tt.Helper()
	kept, err := w.Renew(lease)
	if err != nil {
		tt.Fatal(err)
	}
	return kept
}

func TestLateHeartbeatLeavesASettledRetryAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	t.Parallel()
	tt := tjtest.New(t)
	id, err := queue.Dispatch(tt.Ctx, failing{})
	if err != nil {
		t.Fatal(err)
	}
	w := queue.NewTestWorker(tt.Ctx)
	c := claimOne(tt, w)
	w.Process(c)

	if kept := renew(tt, w, c.Lease); len(kept) != 0 {
		t.Fatalf("a heartbeat after settlement renewed %v", kept)
	}
	if !tjtest.Get[bool](tt, `SELECT lease IS NULL AND run_at > now() + interval '9 minutes' FROM jobs WHERE id = $1`, id) {
		t.Fatal("the retry lost its backoff or kept its lease")
	}
}

func TestReclaimingAReleasedJobFencesTheOldClaim(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	t.Parallel()
	tt := tjtest.New(t)
	if _, err := queue.Dispatch(tt.Ctx, releasing{}); err != nil {
		t.Fatal(err)
	}
	w := queue.NewTestWorker(tt.Ctx)
	old := claimOne(tt, w)
	w.Process(old)
	next := claimOne(tt, w)

	if next.Attempts != old.Attempts || next.Lease == old.Lease {
		t.Fatalf("attempts %d → %d, lease reused: %v", old.Attempts, next.Attempts, next.Lease == old.Lease)
	}
	if kept := renew(tt, w, old.Lease); len(kept) != 0 {
		t.Fatal("the old claim's heartbeat renewed the new claim")
	}
	if kept := renew(tt, w, next.Lease); len(kept) != 1 {
		t.Fatal("the new claim's heartbeat failed")
	}
}

func TestOneShotWorkerWaitsForChildrenOfRunningJobs(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	tt := tjtest.New(t)
	gate, finished = make(chan struct{}), make(chan struct{})
	if _, err := queue.Dispatch(tt.Ctx, gated{}); err != nil {
		t.Fatal(err)
	}
	claims := 0
	queue.SetAfterClaim(func() {
		if claims++; claims == 2 {
			close(gate)
			<-finished
			time.Sleep(50 * time.Millisecond)
		}
	})
	defer queue.SetAfterClaim(func() {})

	if err := queue.Work(tt.Ctx, queue.Worker{Concurrency: 2, StopWhenEmpty: true}); err != nil {
		t.Fatal(err)
	}
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM jobs`); n != 0 {
		t.Fatalf("%d jobs left; the worker stopped before running the child", n)
	}
}
