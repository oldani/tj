package jobs_test

import (
	"context"
	"errors"
	"flag"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/oldani/tj"
	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/queue"
	"github.com/oldani/tj/tjtest"
)

type settings struct{ tj.Settings }

var (
	failing = queue.Define("failing", func(context.Context, struct{}) error { return errors.New("not yet") },
		queue.Options{Tries: 2, Backoff: []time.Duration{10 * time.Minute}})
	releasing = queue.Define("releasing", func(context.Context, struct{}) error { return queue.Release(0) })
	child     = queue.Define("child", func(context.Context, struct{}) error { return nil })
	gated     = queue.Define("gated", func(ctx context.Context, _ struct{}) error {
		<-gate
		_, err := child.Dispatch(ctx, struct{}{})
		close(finished)
		return err
	})
)

var gate, finished chan struct{}

func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run())
	}
	tjtest.Main(m, func() *tj.App {
		return tj.New(func(tj.Mode) settings { return settings{tj.Defaults()} }).
			Migrations(os.DirFS("../../cmd/tj/template/db/migrations")).
			Jobs(failing, releasing, gated, child)
	})
}

func claimOne(tt *tjtest.T, w jobs.TestWorker) jobs.Claim {
	tt.Helper()
	claims, err := w.Claim(1)
	if err != nil || len(claims) != 1 {
		tt.Fatalf("claim: %v (%d claims)", err, len(claims))
	}
	return claims[0]
}

func renew(tt *tjtest.T, w jobs.TestWorker, lease uuid.UUID) []uuid.UUID {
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
	id, err := failing.Dispatch(tt.Ctx, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	w := jobs.NewTestWorker(tt.Ctx)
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
	if _, err := releasing.Dispatch(tt.Ctx, struct{}{}); err != nil {
		t.Fatal(err)
	}
	w := jobs.NewTestWorker(tt.Ctx)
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
	if _, err := gated.Dispatch(tt.Ctx, struct{}{}); err != nil {
		t.Fatal(err)
	}
	claims := 0
	jobs.SetAfterClaim(func() {
		if claims++; claims == 2 {
			close(gate)
			<-finished
			time.Sleep(50 * time.Millisecond)
		}
	})
	defer jobs.SetAfterClaim(func() {})

	if err := jobs.WorkOnce(tt.Ctx, jobs.WorkOptions{Workers: 2}); err != nil {
		t.Fatal(err)
	}
	if n := tjtest.Get[int](tt, `SELECT count(*) FROM jobs`); n != 0 {
		t.Fatalf("%d jobs left; the worker stopped before running the child", n)
	}
}
