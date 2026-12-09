package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oldani/tj/queue"
)

var cronJob = queue.Define("cron-job", func(context.Context, struct{}) error { return nil })

func mustLoad(t *testing.T, zone string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestCronNext(t *testing.T) {
	ny := mustLoad(t, "America/New_York")
	at := func(s string, loc *time.Location) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		spec, after, want string
		loc               *time.Location
	}{
		{"* * * * *", "2026-01-01 10:00", "2026-01-01 10:01", time.UTC},
		{"*/15 * * * *", "2026-01-01 10:07", "2026-01-01 10:15", time.UTC},
		{"0 3 * * *", "2026-01-01 03:00", "2026-01-02 03:00", time.UTC},
		{"0 3 * * *", "2026-01-01 02:59", "2026-01-01 03:00", time.UTC},
		{"@daily", "2026-12-31 23:59", "2027-01-01 00:00", time.UTC},
		{"30 9 * * mon-fri", "2026-01-02 10:00", "2026-01-05 09:30", time.UTC},
		{"0 0 1 * *", "2026-01-15 00:00", "2026-02-01 00:00", time.UTC},
		{"0 0 29 2 *", "2026-03-01 00:00", "2028-02-29 00:00", time.UTC},
		{"0 0 13 * 5", "2026-01-01 00:00", "2026-01-02 00:00", time.UTC},
		{"0 12 * jun sun", "2026-01-01 00:00", "2026-06-07 12:00", time.UTC},
		{"0 0 * * 7", "2026-01-01 00:00", "2026-01-04 00:00", time.UTC},
		{"5-10/5 1,2 * * *", "2026-01-01 01:06", "2026-01-01 01:10", time.UTC},
		{"0 9 * * *", "2026-03-07 10:00", "2026-03-08 09:00", ny},
		{"30 2 * * *", "2026-03-07 03:00", "2026-03-09 02:30", ny},
	} {
		got := cronJob.Cron(tc.spec, struct{}{}).In(tc.loc).Next(at(tc.after, tc.loc))
		if want := at(tc.want, tc.loc); !got.Equal(want) {
			t.Errorf("%q after %s = %s, want %s", tc.spec, tc.after, got.In(tc.loc), want)
		}
	}
}

func TestCronAdvancesAcrossClockChanges(t *testing.T) {
	matches := map[string]func(l time.Time) bool{
		"* * * * *":    func(time.Time) bool { return true },
		"30 1 * * *":   func(l time.Time) bool { return l.Hour() == 1 && l.Minute() == 30 },
		"0 * * * *":    func(l time.Time) bool { return l.Minute() == 0 },
		"*/15 2 * * *": func(l time.Time) bool { return l.Hour() == 2 && l.Minute()%15 == 0 },
		"0 0 * * *":    func(l time.Time) bool { return l.Hour() == 0 && l.Minute() == 0 },
		"45 23 * * *":  func(l time.Time) bool { return l.Hour() == 23 && l.Minute() == 45 },
		"0 2 * * sun":  func(l time.Time) bool { return l.Weekday() == time.Sunday && l.Hour() == 2 && l.Minute() == 0 },
	}
	days := map[string][]string{
		"America/New_York":    {"2026-03-08", "2026-11-01"},
		"America/Havana":      {"2026-03-08", "2026-11-01"},
		"Australia/Lord_Howe": {"2026-04-05", "2026-10-04"},
	}
	for zone, dates := range days {
		loc := mustLoad(t, zone)
		for spec, match := range matches {
			p := cronJob.Cron(spec, struct{}{}).In(loc)
			for _, date := range dates {
				day, _ := time.ParseInLocation(time.DateOnly, date, loc)
				for after := day.Add(-2 * time.Hour); after.Before(day.Add(28 * time.Hour)); after = after.Add(7 * time.Minute) {
					want := after.Truncate(time.Minute).Add(time.Minute)
					for !match(want.In(loc)) {
						want = want.Add(time.Minute)
					}
					if got := p.Next(after); !got.Equal(want) {
						t.Fatalf("%s %q: Next(%s) = %s, want %s", zone, spec, after.Format(time.RFC3339),
							got.Format(time.RFC3339), want.Format(time.RFC3339))
					}
				}
			}
		}
	}
}

func TestEveryNext(t *testing.T) {
	from := time.Date(2026, 1, 1, 10, 20, 0, 0, time.UTC)
	for every, want := range map[time.Duration]time.Time{
		time.Hour:        time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC),
		15 * time.Minute: time.Date(2026, 1, 1, 10, 30, 0, 0, time.UTC),
		time.Second:      time.Date(2026, 1, 1, 10, 20, 1, 0, time.UTC),
	} {
		if got := cronJob.Every(every, struct{}{}).Next(from); !got.Equal(want) {
			t.Errorf("every %s: Next = %s, want %s", every, got, want)
		}
	}
}

func TestPeriodicString(t *testing.T) {
	type reportArgs struct{ Kind string }
	report := queue.Define("report", func(context.Context, reportArgs) error { return nil })
	ny := mustLoad(t, "America/New_York")
	for got, want := range map[string]string{
		cronJob.Every(time.Hour, struct{}{}).String():                    "cron-job every 1h0m0s",
		report.Cron("@daily", reportArgs{Kind: "sales"}).In(ny).String(): `report @daily America/New_York {"Kind":"sales"}`,
		report.Cron("0 3 * * *", reportArgs{}).String():                  `report 0 3 * * * {"Kind":""}`,
	} {
		if got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	}
}

func TestScheduleRejects(t *testing.T) {
	for name, schedule := range map[string]func(){
		"sub-second":  func() { cronJob.Every(time.Millisecond, struct{}{}) },
		"never runs":  func() { cronJob.Cron("0 0 31 2 *", struct{}{}) },
		"In on Every": func() { cronJob.Every(time.Hour, struct{}{}).In(time.UTC) },
	} {
		mustPanic(t, name, schedule)
	}
	for _, spec := range []string{"", "* * *", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "5-1 * * * *", "x * * * *"} {
		mustPanic(t, "cron "+spec, func() { cronJob.Cron(spec, struct{}{}) })
	}
}

func TestDefineRejects(t *testing.T) {
	handler := func(context.Context, struct{}) error { return nil }
	for name, define := range map[string]func(){
		"nil handler": func() { queue.Define[struct{}]("nil", nil) },
		"two Options": func() { queue.Define("two", handler, queue.Options{}, queue.Options{}) },
		"empty name":  func() { queue.Define("", handler) },
		"spaced name": func() { queue.Define("send welcome", handler) },
		"long name":   func() { queue.Define(strings.Repeat("j", 101), handler) },
		"long queue":  func() { queue.Define("long-queue", handler, queue.Options{Queue: strings.Repeat("q", 101)}) },
	} {
		mustPanic(t, name, define)
	}
	queue.Define(strings.Repeat("j", 100), handler, queue.Options{Queue: strings.Repeat("q", 100)})
}
