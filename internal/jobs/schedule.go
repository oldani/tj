package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"time"

	"github.com/oldani/tj/pg"
)

type Periodic struct {
	job     Definition
	payload []byte
	args    string
	every   time.Duration
	cron    *cronSpec
	spec    string
	loc     *time.Location
}

func Every(job Definition, d time.Duration, args any) *Periodic {
	if d < time.Second {
		panic(fmt.Sprintf("queue: %s.Every(%s): the interval must be at least a second", job.Name(), d))
	}
	return newPeriodic(job, args, &Periodic{every: d, spec: "every " + d.String()})
}

func Cron(job Definition, spec string, args any) *Periodic {
	c, err := parseCron(spec)
	if err != nil {
		panic(fmt.Sprintf("queue: %s.Cron(%q): %v", job.Name(), spec, err))
	}
	return newPeriodic(job, args, &Periodic{cron: c, spec: spec, loc: time.UTC})
}

func newPeriodic(job Definition, args any, p *Periodic) *Periodic {
	p.job = job
	b, err := json.Marshal(args, json.Deterministic(true))
	if err != nil {
		panic(fmt.Sprintf("queue: encode %s: %v", job.Name(), err))
	}
	p.payload = b
	if s := string(b); s != "{}" {
		p.args = s
	}
	if p.Next(time.Now()).IsZero() {
		panic(fmt.Sprintf("queue: the schedule %q never runs", p.spec))
	}
	return p
}

func (p *Periodic) In(loc *time.Location) *Periodic {
	if p.cron == nil {
		panic("queue: In applies to Cron schedules")
	}
	cp := *p
	cp.loc = loc
	return &cp
}

func (p *Periodic) String() string {
	if p.args == "" {
		return p.when()
	}
	return p.when() + " " + p.args
}

func (p *Periodic) when() string {
	s := p.job.Name() + " " + p.spec
	if p.cron != nil && p.loc != time.UTC {
		s += " " + p.loc.String()
	}
	return s
}

func (p *Periodic) key() string {
	if p.args == "" {
		return p.when()
	}
	sum := sha256.Sum256([]byte(p.args))
	return p.when() + " " + hex.EncodeToString(sum[:8])
}

func (p *Periodic) Next(after time.Time) time.Time {
	if p.cron != nil {
		return p.cron.next(after, p.loc)
	}
	return after.Truncate(p.every).Add(p.every)
}

type NextRun struct {
	Schedule *Periodic
	Last     time.Time
	Next     time.Time
}

func NextRuns(ctx context.Context, entries []*Periodic) ([]NextRun, error) {
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = e.key()
	}
	rows, err := pg.Select[scheduleState](ctx, `SELECT name, last_run_at, created_at FROM tj_job_schedules WHERE name = ANY($1)`, keys)
	if err != nil {
		return nil, err
	}
	known := make(map[string]scheduleState, len(rows))
	for _, r := range rows {
		known[r.Name] = r
	}
	now := time.Now()
	out := make([]NextRun, len(entries))
	for i, e := range entries {
		out[i] = NextRun{Schedule: e}
		from := now
		if r, ok := known[keys[i]]; ok {
			from = r.CreatedAt
			if r.LastRunAt != nil {
				from, out[i].Last = *r.LastRunAt, *r.LastRunAt
			}
		}
		out[i].Next = e.Next(from)
		if out[i].Next.Before(now) {
			out[i].Next = now
		}
	}
	return out, nil
}

type scheduleState struct {
	Name      string
	LastRunAt *time.Time
	CreatedAt time.Time
}

type scheduleRow struct {
	Name  string
	Since time.Time
}

func runSchedule(ctx context.Context, log *slog.Logger, entries []*Periodic) {
	for ctx.Err() == nil {
		wait, err := scheduleTick(ctx, log, entries, time.Now())
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Warn("queue: run the schedule", "err", err)
			wait = 10 * time.Second
		}
		sleep(ctx, wait)
	}
}

func scheduleTick(ctx context.Context, log *slog.Logger, entries []*Periodic, now time.Time) (time.Duration, error) {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.key()
	}
	if _, err := pg.Exec(ctx, `INSERT INTO tj_job_schedules (name, created_at)
		SELECT unnest($1::text[]), $2 ON CONFLICT (name) DO NOTHING`, names, now); err != nil {
		return 0, err
	}
	rows, err := pg.Select[scheduleRow](ctx, `SELECT name, coalesce(last_run_at, created_at) AS since
		FROM tj_job_schedules WHERE name = ANY($1)`, names)
	if err != nil {
		return 0, err
	}
	last := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		last[r.Name] = r.Since
	}

	wait := time.Minute
	for _, e := range entries {
		due := e.Next(last[e.key()])
		if due.After(now) {
			wait = min(wait, due.Sub(now))
			continue
		}
		if err := enqueue(ctx, log, e, due, now); err != nil {
			return 0, err
		}
		wait = min(wait, e.Next(now).Sub(now))
	}
	return max(wait, 0), nil
}

func enqueue(ctx context.Context, log *slog.Logger, e *Periodic, due, now time.Time) error {
	return pg.Tx(ctx, func(ctx context.Context) error {
		n, err := pg.Exec(ctx, `UPDATE tj_job_schedules SET last_run_at = $2 WHERE name = $1 AND coalesce(last_run_at, created_at) < $3`,
			e.key(), now, due)
		if err != nil || n == 0 {
			return err
		}
		id, err := insert(ctx, e.job.Name(), e.job.definition().opts.Queue, e.payload, 0)
		if err == nil {
			log.Info("scheduled job queued", "schedule", e.key(), "job_id", id.String())
		}
		return err
	})
}
