package tj

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/pg"
	"github.com/oldani/tj/queue"
)

func (a *App) queueCommands(open opener) []*cli.Command {
	db := func(fn func(context.Context, *Instance, *cli.Command) error) cli.ActionFunc {
		return withInstance(open, false, fn)
	}
	return []*cli.Command{
		{
			Name:  "queue",
			Usage: "Run and manage background jobs",
			Commands: []*cli.Command{
				{
					Name:  "work",
					Usage: "Run queued jobs and the schedule until stopped",
					Flags: []cli.Flag{
						&cli.StringFlag{Name: "queue", Usage: "queues to work, highest priority first (default: QUEUES, or every queue)"},
						&cli.IntFlag{Name: "concurrency", Usage: "jobs to run at once (default: WORKERS, or 1)"},
						&cli.BoolFlag{Name: "stop-when-empty", Usage: "exit once no job is ready, without running the schedule"},
					},
					Action: withInstance(open, true, a.work),
				},
				{
					Name:  "failed",
					Usage: "List failed jobs, newest first",
					Action: db(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
						return listFailed(ctx, cmd.Root().Writer)
					}),
				},
				{
					Name:      "retry",
					Usage:     "Queue failed jobs again with fresh attempts",
					ArgsUsage: "<id>... | all",
					Action: db(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
						return retryFailed(ctx, cmd)
					}),
				},
				{
					Name:      "forget",
					Usage:     "Delete failed jobs",
					ArgsUsage: "<id>...",
					Action: db(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
						ids, err := jobIDs(cmd.Args().Slice())
						if err != nil {
							return err
						}
						n, err := pg.Exec(ctx, `DELETE FROM failed_jobs WHERE id = ANY($1::uuid[])`, ids)
						if err != nil {
							return err
						}
						fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d failed jobs\n", n)
						return missing(n, len(ids))
					}),
				},
				{
					Name:  "flush",
					Usage: "Delete failed jobs",
					Flags: []cli.Flag{&cli.IntFlag{Name: "hours", Usage: "keep jobs that failed in the last N hours"}},
					Action: db(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
						n, err := pg.Exec(ctx, `DELETE FROM failed_jobs WHERE failed_at <= now() - $1::interval`,
							time.Duration(cmd.Int("hours"))*time.Hour)
						if err != nil {
							return err
						}
						fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d failed jobs\n", n)
						return nil
					}),
				},
				{
					Name:      "clear",
					Usage:     "Delete every job on a queue, including running ones",
					ArgsUsage: "<queue>",
					Action: db(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
						if cmd.Args().Len() != 1 {
							return UsageError("expected one <queue>")
						}
						n, err := pg.Exec(ctx, `DELETE FROM jobs WHERE queue = $1`, cmd.Args().First())
						if err != nil {
							return err
						}
						fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d jobs from %s\n", n, cmd.Args().First())
						return nil
					}),
				},
			},
		},
		{
			Name:  "schedule",
			Usage: "Inspect scheduled jobs",
			Commands: []*cli.Command{{
				Name:  "list",
				Usage: "List scheduled jobs with their next run",
				Action: db(func(ctx context.Context, _ *Instance, cmd *cli.Command) error {
					return a.listSchedule(ctx, cmd.Root().Writer)
				}),
			}},
		},
	}
}

func (a *App) work(ctx context.Context, i *Instance, cmd *cli.Command) error {
	s := i.Settings
	w := queue.Worker{
		Queues:        s.Queues,
		Concurrency:   cmd.Int("concurrency"),
		StopWhenEmpty: cmd.Bool("stop-when-empty"),
	}
	if cmd.IsSet("queue") {
		w.Queues = core.List(cmd.String("queue"))
	}
	if w.Concurrency <= 0 {
		w.Concurrency = max(s.Workers, 1)
	}
	if !w.StopWhenEmpty {
		w.Schedule = a.schedule
	}
	if s.Mode == ModeServe && !term.IsTerminal(int(os.Stderr.Fd())) {
		ctx = core.WithLogger(ctx, newLogger(ModeServe, s.LogLevel))
	}
	if !w.StopWhenEmpty {
		core.Logger(ctx).Info("working", "jobs", w.Concurrency, "queues", queuesLabel(w.Queues),
			"schedules", len(w.Schedule), "version", version)
	}
	return queue.Work(ctx, w)
}

type failedJob struct {
	ID       uuid.UUID
	Queue    string
	Kind     string
	Attempts int
	Error    string
	FailedAt time.Time
}

func listFailed(ctx context.Context, out io.Writer) error {
	jobs, err := pg.Select[failedJob](ctx, `SELECT id, queue, kind, attempts, error, failed_at
		FROM failed_jobs ORDER BY failed_at DESC, id DESC`)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tJOB\tQUEUE\tATTEMPTS\tFAILED AT\tERROR")
	for _, j := range jobs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", j.ID, j.Kind, j.Queue, j.Attempts,
			j.FailedAt.Local().Format(time.DateTime), firstLine(j.Error, 80))
	}
	return w.Flush()
}

func retryFailed(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	all := len(args) == 1 && args[0] == "all"
	var ids []string
	if !all {
		var err error
		if ids, err = jobIDs(args); err != nil {
			return err
		}
	}
	var n int64
	err := pg.Tx(ctx, func(ctx context.Context) error {
		queues, err := pg.Select[string](ctx, `WITH f AS (
				DELETE FROM failed_jobs WHERE $1 OR id = ANY($2::uuid[])
				RETURNING id, queue, kind, payload, created_at)
			INSERT INTO jobs (id, queue, kind, payload, created_at)
			SELECT id, queue, kind, payload, created_at FROM f RETURNING queue`, all, ids)
		if err != nil {
			return err
		}
		n = int64(len(queues))
		_, err = pg.Exec(ctx, `SELECT pg_notify('tj_jobs', q) FROM unnest($1::text[]) AS q`, queues)
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Root().ErrWriter, "queued %d jobs again\n", n)
	if all {
		return nil
	}
	return missing(n, len(ids))
}

func jobIDs(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, UsageError("expected at least one <id>")
	}
	for _, a := range args {
		if _, err := uuid.Parse(a); err != nil {
			return nil, UsageError("%q is not a job ID", a)
		}
	}
	return args, nil
}

func missing(found int64, want int) error {
	if n := int64(want) - found; n > 0 {
		return fmt.Errorf("%d of the IDs match no failed job", n)
	}
	return nil
}

func firstLine(s string, n int) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > n {
		s = s[:n-1] + "…"
	}
	return s
}

type scheduleRow struct {
	Name      string
	LastRunAt *time.Time
	CreatedAt time.Time
}

func (a *App) listSchedule(ctx context.Context, out io.Writer) error {
	rows, err := pg.Select[scheduleRow](ctx, `SELECT name, last_run_at, created_at FROM job_schedules`)
	if err != nil {
		return err
	}
	known := map[string]scheduleRow{}
	for _, r := range rows {
		known[r.Name] = r
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NEXT RUN\tLAST RUN\tSCHEDULE")
	now := time.Now()
	for _, e := range a.schedule {
		from, lastRun := now, "never"
		if r, ok := known[e.String()]; ok {
			from = r.CreatedAt
			if r.LastRunAt != nil {
				from = *r.LastRunAt
				lastRun = from.Local().Format(time.DateTime)
			}
		}
		next := e.Next(from)
		if next.Before(now) {
			next = now
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", next.Local().Format(time.DateTime), lastRun, e.String())
	}
	return w.Flush()
}
