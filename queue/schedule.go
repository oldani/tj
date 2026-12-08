package queue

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
	job   Job
	kind  string
	args  string
	every time.Duration
	cron  *cronSpec
	spec  string
	loc   *time.Location
}

func Every(d time.Duration, job Job) *Periodic {
	if d < time.Second {
		panic(fmt.Sprintf("queue: Every(%s): the interval must be at least a second", d))
	}
	return newPeriodic(job, &Periodic{every: d, spec: "every " + d.String()})
}

func Cron(spec string, job Job) *Periodic {
	c, err := parseCron(spec)
	if err != nil {
		panic(fmt.Sprintf("queue: Cron(%q): %v", spec, err))
	}
	return newPeriodic(job, &Periodic{cron: c, spec: spec, loc: time.UTC})
}

func newPeriodic(job Job, p *Periodic) *Periodic {
	p.job = job
	p.kind = KindOf(job)
	b, err := json.Marshal(job, json.Deterministic(true))
	if err != nil {
		panic(fmt.Sprintf("queue: encode %s: %v", p.kind, err))
	}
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

func (p *Periodic) Job() Job { return p.job }

func (p *Periodic) String() string {
	s := p.kind + " " + p.spec
	if p.cron != nil && p.loc != time.UTC {
		s += " " + p.loc.String()
	}
	return s
}

func (p *Periodic) Args() string { return p.args }

func (p *Periodic) Key() string {
	if p.args == "" {
		return p.String()
	}
	sum := sha256.Sum256([]byte(p.args))
	return p.String() + " " + hex.EncodeToString(sum[:8])
}

func (p *Periodic) Next(after time.Time) time.Time {
	if p.cron != nil {
		return p.cron.next(after, p.loc)
	}
	return after.Truncate(p.every).Add(p.every)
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
		names[i] = e.Key()
	}
	if _, err := pg.Exec(ctx, `INSERT INTO job_schedules (name, created_at)
		SELECT unnest($1::text[]), $2 ON CONFLICT (name) DO NOTHING`, names, now); err != nil {
		return 0, err
	}
	rows, err := pg.Select[scheduleRow](ctx, `SELECT name, coalesce(last_run_at, created_at) AS since
		FROM job_schedules WHERE name = ANY($1)`, names)
	if err != nil {
		return 0, err
	}
	last := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		last[r.Name] = r.Since
	}

	wait := time.Minute
	for _, e := range entries {
		due := e.Next(last[e.Key()])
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
		n, err := pg.Exec(ctx, `UPDATE job_schedules SET last_run_at = $2 WHERE name = $1 AND coalesce(last_run_at, created_at) < $3`,
			e.Key(), now, due)
		if err != nil || n == 0 {
			return err
		}
		id, err := Dispatch(ctx, e.job)
		if err == nil {
			log.Info("scheduled job queued", "schedule", e.String(), "job_id", id.String())
		}
		return err
	})
}
