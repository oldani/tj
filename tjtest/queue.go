package tjtest

import (
	"encoding/json/v2"

	"github.com/oldani/tj/internal/jobs"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/queue"
)

func (t *T) RunJobs() *T {
	t.Helper()
	if err := jobs.WorkOnce(t.Ctx, jobs.WorkOptions{}); err != nil {
		t.Fatalf("tjtest: run jobs: %v", err)
	}
	return t
}

func (t *T) Queued[A any](job *queue.Job[A]) []A {
	t.Helper()
	if !jobs.RegistryOf(t.Ctx).Has(job) {
		t.Fatalf("tjtest: %s is not registered with app.Jobs", job.Name())
	}
	payloads, err := pg.Select[[]byte](t.Ctx, `SELECT payload FROM tj_jobs WHERE job = $1 ORDER BY run_at, id`, job.Name())
	if err != nil {
		t.Fatalf("tjtest: queued jobs: %v", err)
	}
	out := make([]A, len(payloads))
	for i, p := range payloads {
		if err := json.Unmarshal(p, &out[i]); err != nil {
			t.Fatalf("tjtest: decode %s: %v", job.Name(), err)
		}
	}
	return out
}

func (t *T) AssertQueued[A any](job *queue.Job[A], match ...func(A) bool) *T {
	t.Helper()
	if countMatching(t.Queued(job), match) == 0 {
		t.Fatalf("no queued %s matches", job.Name())
	}
	return t
}

func (t *T) AssertNotQueued[A any](job *queue.Job[A], match ...func(A) bool) *T {
	t.Helper()
	if n := countMatching(t.Queued(job), match); n > 0 {
		t.Fatalf("%d queued %s match, want none", n, job.Name())
	}
	return t
}

func countMatching[A any](jobs []A, match []func(A) bool) int {
	n := 0
	for _, j := range jobs {
		ok := true
		for _, m := range match {
			ok = ok && m(j)
		}
		if ok {
			n++
		}
	}
	return n
}
