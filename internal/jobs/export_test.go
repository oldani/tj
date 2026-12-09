package jobs

import (
	"context"

	"github.com/google/uuid"
)

type Claim = row

func SetAfterClaim(f func()) { afterClaim = f }

type TestWorker struct{ w *worker }

func NewTestWorker(ctx context.Context) TestWorker {
	return TestWorker{newWorker(ctx, WorkOptions{}, false)}
}

func (t TestWorker) Claim(n int) ([]Claim, error) { return t.w.claim(n) }

func (t TestWorker) Process(c Claim) { t.w.process(t.w.jobCtx, c) }

func (t TestWorker) Renew(leases ...uuid.UUID) ([]uuid.UUID, error) { return t.w.renew(leases) }
