package tjtest

import (
	"encoding/json/v2"
	"reflect"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/queue"
)

func (t *T) RunJobs() *T {
	t.Helper()
	if err := queue.Work(t.Ctx, queue.Worker{StopWhenEmpty: true}); err != nil {
		t.Fatalf("tjtest: run jobs: %v", err)
	}
	return t
}

func (t *T) Queued[J queue.Job]() []J {
	t.Helper()
	kind, ok := core.JobsOf(t.Ctx).Kind(reflect.TypeFor[J]())
	if !ok {
		t.Fatalf("tjtest: %v is not registered with app.Jobs", reflect.TypeFor[J]())
	}
	payloads, err := pg.Select[[]byte](t.Ctx, `SELECT payload FROM jobs WHERE kind = $1 ORDER BY run_at, id`, kind)
	if err != nil {
		t.Fatalf("tjtest: queued jobs: %v", err)
	}
	out := make([]J, len(payloads))
	for i, p := range payloads {
		if err := json.Unmarshal(p, &out[i]); err != nil {
			t.Fatalf("tjtest: decode %s: %v", kind, err)
		}
	}
	return out
}

func (t *T) AssertQueued[J queue.Job](match ...func(J) bool) *T {
	t.Helper()
	if countMatching(t.Queued[J](), match) == 0 {
		t.Fatalf("no queued %v matches", reflect.TypeFor[J]())
	}
	return t
}

func (t *T) AssertNotQueued[J queue.Job](match ...func(J) bool) *T {
	t.Helper()
	if n := countMatching(t.Queued[J](), match); n > 0 {
		t.Fatalf("%d queued %v match, want none", n, reflect.TypeFor[J]())
	}
	return t
}

func countMatching[J any](jobs []J, match []func(J) bool) int {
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
