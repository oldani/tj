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
	"github.com/oldani/tj/internal/jobs"
)

func (a *App) queueCommands(open opener) []*cli.Command {
	db := func(fn func(context.Context, *cli.Command) error) cli.ActionFunc {
		return withInstance(open, false, func(ctx context.Context, _ *Instance, cmd *cli.Command) error { return fn(ctx, cmd) })
	}
	return []*cli.Command{{
		Name:  "queue",
		Usage: "Run and manage background jobs",
		Commands: []*cli.Command{
			{
				Name:  "work",
				Usage: "Run queued jobs and the schedule until stopped",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "queues", Usage: "queues to work, highest priority first (default: QUEUES, or every queue)"},
					&cli.IntFlag{Name: "workers", Usage: "jobs to run at once (default: WORKERS, or 1)"},
					&cli.BoolFlag{Name: "once", Usage: "run the jobs that are ready, then exit, without the schedule"},
				},
				Action: withInstance(open, true, a.work),
			},
			{
				Name:   "failed",
				Usage:  "List failed jobs, newest first",
				Action: db(listFailed),
			},
			{
				Name:      "retry",
				Usage:     "Queue failed jobs again with fresh attempts",
				ArgsUsage: "<id>... | all",
				Action:    db(retryFailed),
			},
			{
				Name:      "forget",
				Usage:     "Delete failed jobs by ID, by age or all of them",
				ArgsUsage: "<id>...",
				Flags: []cli.Flag{
					&cli.DurationFlag{Name: "older-than", Usage: "delete jobs that failed at least this long ago, like 24h"},
					&cli.BoolFlag{Name: "all", Usage: "delete every failed job"},
				},
				Action: db(forgetFailed),
			},
			{
				Name:      "clear",
				Usage:     "Delete the jobs waiting on a queue; running jobs finish",
				ArgsUsage: "<queue>",
				Action: db(func(ctx context.Context, cmd *cli.Command) error {
					if cmd.Args().Len() != 1 {
						return UsageError("expected one <queue>")
					}
					n, err := jobs.Clear(ctx, cmd.Args().First())
					if err != nil {
						return err
					}
					fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d jobs from %s\n", n, cmd.Args().First())
					return nil
				}),
			},
			{
				Name:  "schedule",
				Usage: "List scheduled jobs with their next run",
				Action: db(func(ctx context.Context, cmd *cli.Command) error {
					return a.listSchedule(ctx, cmd.Root().Writer)
				}),
			},
		},
	}}
}

func (a *App) work(ctx context.Context, i *Instance, cmd *cli.Command) error {
	if err := i.checkOwnTables(ctx); err != nil {
		return err
	}
	s := i.settings
	opts := jobs.WorkOptions{Queues: s.Queues, Workers: cmd.Int("workers")}
	if cmd.IsSet("queues") {
		opts.Queues = core.List(cmd.String("queues"))
	}
	if opts.Workers <= 0 {
		opts.Workers = max(s.Workers, 1)
	}
	if s.Mode == ModeServe && !term.IsTerminal(int(os.Stderr.Fd())) {
		ctx = core.WithLogger(ctx, newLogger(ModeServe, s.LogLevel))
	}
	if cmd.Bool("once") {
		return jobs.WorkOnce(ctx, opts)
	}
	core.Logger(ctx).Info("working", "workers", opts.Workers, "queues", queuesLabel(opts.Queues),
		"schedules", len(a.jobs.Schedule()), "version", version)
	return jobs.Work(ctx, opts)
}

func listFailed(ctx context.Context, cmd *cli.Command) error {
	w := tabwriter.NewWriter(cmd.Root().Writer, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tJOB\tQUEUE\tATTEMPTS\tFAILED AT\tERROR")
	for j, err := range jobs.Failed(ctx) {
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", j.ID, j.Job, j.Queue, j.Attempts,
			j.FailedAt.Local().Format(time.DateTime), firstLine(j.Error, 80))
	}
	return w.Flush()
}

func retryFailed(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) == 1 && args[0] == "all" {
		n, err := jobs.RetryAll(ctx)
		if err == nil {
			fmt.Fprintf(cmd.Root().ErrWriter, "queued %d jobs again\n", n)
		}
		return err
	}
	ids, err := jobIDs(args)
	if err != nil {
		return err
	}
	n, err := jobs.Retry(ctx, ids...)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.Root().ErrWriter, "queued %d jobs again\n", n)
	return missing(n, len(ids))
}

func forgetFailed(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	modes := 0
	for _, set := range []bool{len(args) > 0, cmd.IsSet("older-than"), cmd.Bool("all")} {
		if set {
			modes++
		}
	}
	if modes != 1 {
		return UsageError("expected <id>..., --older-than or --all")
	}
	var n int64
	var err error
	switch {
	case cmd.IsSet("older-than"):
		age := cmd.Duration("older-than")
		if age <= 0 {
			return UsageError("--older-than needs a positive duration, like 24h; use --all to delete every failed job")
		}
		n, err = jobs.ForgetOlder(ctx, age)
	case cmd.Bool("all"):
		n, err = jobs.ForgetAll(ctx)
	default:
		var ids []uuid.UUID
		if ids, err = jobIDs(args); err != nil {
			return err
		}
		if n, err = jobs.Forget(ctx, ids...); err == nil {
			err = missing(n, len(ids))
		}
	}
	if n > 0 || err == nil {
		fmt.Fprintf(cmd.Root().ErrWriter, "deleted %d failed jobs\n", n)
	}
	return err
}

func jobIDs(args []string) ([]uuid.UUID, error) {
	if len(args) == 0 {
		return nil, UsageError("expected at least one <id>")
	}
	ids := make([]uuid.UUID, len(args))
	for i, a := range args {
		id, err := uuid.Parse(a)
		if err != nil {
			return nil, UsageError("%q is not a job ID", a)
		}
		ids[i] = id
	}
	return ids, nil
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

func (a *App) listSchedule(ctx context.Context, out io.Writer) error {
	runs, err := jobs.NextRuns(ctx, a.jobs.Schedule())
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NEXT RUN\tLAST RUN\tSCHEDULE")
	for _, r := range runs {
		last := "never"
		if !r.Last.IsZero() {
			last = r.Last.Local().Format(time.DateTime)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", r.Next.Local().Format(time.DateTime), last, r.Schedule)
	}
	return w.Flush()
}
