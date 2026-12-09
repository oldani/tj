# Jobs — `tj/queue`

Background jobs live in tj's `tj_jobs` table in your database and run on workers
that claim them with `FOR UPDATE SKIP LOCKED`. `queue.Define` names a job and
gives it a handler that receives the job's arguments. The arguments are stored
as JSON, so pass IDs, not open resources. Name the definition after the action
(`SendWelcome`) and its arguments type after the thing (`Welcome`). List every
definition in `Jobs(...)` in `main.go` (the scaffold's `jobs.All`). The name is what's stored, so renaming the Go
variable or type is safe. Two definitions with the same name panic at startup.

```go
type Welcome struct {
	UserID uuid.UUID
}

var SendWelcome = queue.Define("send-welcome", func(ctx context.Context, a Welcome) error {
	user, err := db.FindUser(ctx, a.UserID)
	if err != nil {
		return err
	}
	return services.From(ctx).Mail.Welcome(ctx, user.Email)
}, queue.Options{Queue: "mail", Tries: 5, Backoff: []time.Duration{10 * time.Second, time.Minute}})

var PruneSessions = queue.Define("prune-sessions", func(ctx context.Context, _ struct{}) error {
	_, err := auth.PruneSessions(ctx)
	return err
})

var ChargeCard = queue.Define("charge-card", chargeCard, queue.Options{Tries: 3}).
	OnFail(func(ctx context.Context, a Charge, err error) error { // after the last try
		return db.MarkOrderUnpaid(ctx, a.OrderID, err.Error())
	})

id, err := jobs.SendWelcome.Dispatch(c, jobs.Welcome{UserID: user.ID})
jobs.SendWelcome.Dispatch(c, args, queue.Delay(10*time.Minute)) // or queue.At(t)
jobs.SendWelcome.Dispatch(c, args, queue.On("high"))            // overrides Options.Queue
jobs.PruneSessions.Dispatch(c, struct{}{})
```

- **Transactions:** inside `pg.Tx`, `Dispatch` inserts with the transaction, so the
  job exists only if the transaction commits and a worker never sees it before
  your rows. Workers wake on `NOTIFY` at commit and poll every 2s for delayed jobs.
- **Options:** `Queue` (`default`; 1–100 bytes), `Tries` (1), `Backoff` (the wait before each
  retry, the last repeating; none), `Timeout` (1m; the job's `ctx` ends, so pass
  it on). The queue is fixed when a job is dispatched. The worker uses the
  `Tries`, `Backoff` and `Timeout` of the definition it runs, so a deploy changes
  jobs already queued. A job name has 1–100 bytes and no spaces; `Define` panics
  on a bad name or options.
- **Outcomes:** `nil` deletes the job. An error retries it while tries remain, or
  fails it. `queue.Fail(err)` fails it now; `queue.Release(d)` runs it again after
  `d` without using a try. Panics are recovered and count as errors
  (`*queue.PanicError` has the stack); a timeout is `*queue.TimeoutError`.
- **Failures** move the job to `tj_failed_jobs`, call the `OnFail` hook if it has
  one, and log one ERROR line `job failed` with `job`, `job_id`, `queue`,
  `attempt` and `err`. A retry is a WARN line, a success INFO. `OnFail` returns a
  copy of the definition, so chain it where you declare the job.
- **Inside a job** (and its `OnFail`), `ctx` carries the settings, pool,
  storage and services. `tj.Log(ctx)` is a logger tagged with the job, and
  `queue.AttemptOf(ctx)` gives its `ID`, `Job` name, `Queue` and attempt
  `Number`. The job ID makes a good idempotency key.
- **Crashes:** a running job holds a one-minute lease that its worker renews; if
  the worker dies, another claims the job when the lease ends, and that lost run
  counts as a try (`queue.ErrAbandoned` when none remain). On SIGTERM a worker
  stops claiming, waits `ShutdownTimeout` for running jobs, then cancels them and
  gives the try back. Jobs can run twice, so make them idempotent.

## Workers

`WORKERS=4` makes `serve` run four workers beside the HTTP server (the
scaffold's `.env` sets 2 for `tj dev`). Each worker runs one job at a time. To
scale them apart, run workers in their own process:

```sh
shop queue work                                     # WORKERS workers (or 1), QUEUES or every queue, and the schedule
shop queue work --queues high,default --workers 8   # drain high before default
shop queue work --once                              # run what's ready, then exit (CI, cron); no schedule; 1 on a database error
```

A worker logs JSON on stdout like `serve` when stderr isn't a terminal. Restart
workers on deploy like the server; SIGTERM drains them.

```sh
shop queue failed                    # failed jobs, newest first
shop queue retry <id>... | all       # queue them again with fresh tries
shop queue forget <id>...            # delete failed jobs; or --older-than 24h, or --all
shop queue clear <queue>             # delete a queue's waiting jobs; running ones finish
shop queue schedule                  # each schedule's next and last run
```

## Schedule

Every process that runs workers also runs the schedule, and each run is queued
exactly once however many there are. A run that was due while no worker was up
is queued once when one starts.

```go
var Schedule = []*queue.Periodic{
	SyncFeeds.Every(5*time.Minute, Feeds{Source: "rss"}),                    // :00, :05, … (UTC)
	PruneSessions.Cron("0 3 * * *", struct{}{}),                             // 03:00 UTC
	SendDigest.Cron("30 9 * * mon-fri", Digest{Team: "sales"}).In(newYork), // 5 fields, names, @daily
}
```

A scheduled job is registered automatically. Its name, spec and a hash of its
arguments identify it in `tj_job_schedules`, so `Report.Every(time.Hour,
ReportArgs{Kind: "sales"})` and `ReportArgs{Kind: "ops"}` are separate
schedules; changing the arguments or spec starts a new schedule that first runs
at its next slot. `queue schedule` prints each one's next and last run.
