package queue

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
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
		c, err := parseCron(tc.spec)
		if err != nil {
			t.Fatalf("%s: %v", tc.spec, err)
		}
		got := c.next(at(tc.after, tc.loc), tc.loc)
		if want := at(tc.want, tc.loc); !got.Equal(want) {
			t.Errorf("%q after %s = %s, want %s", tc.spec, tc.after, got.In(tc.loc), want)
		}
	}
}

func TestCronAdvancesAcrossClockChanges(t *testing.T) {
	specs := []string{"* * * * *", "30 1 * * *", "0 * * * *", "*/15 2 * * *", "0 0 * * *", "45 23 * * *", "0 2 * * sun"}
	days := map[string][]string{
		"America/New_York":    {"2026-03-08", "2026-11-01"},
		"America/Havana":      {"2026-03-08", "2026-11-01"},
		"Australia/Lord_Howe": {"2026-04-05", "2026-10-04"},
	}
	for zone, dates := range days {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range specs {
			c, err := parseCron(spec)
			if err != nil {
				t.Fatal(err)
			}
			for _, date := range dates {
				day, _ := time.ParseInLocation(time.DateOnly, date, loc)
				for after := day.Add(-2 * time.Hour); after.Before(day.Add(28 * time.Hour)); after = after.Add(7 * time.Minute) {
					got := c.next(after, loc)
					if want := bruteNext(c, after, loc); !got.Equal(want) {
						t.Fatalf("%s %q: next(%s) = %s, want %s", zone, spec, after.Format(time.RFC3339),
							got.Format(time.RFC3339), want.Format(time.RFC3339))
					}
				}
			}
		}
	}
}

func bruteNext(c *cronSpec, after time.Time, loc *time.Location) time.Time {
	for t := after.Truncate(time.Minute).Add(time.Minute); ; t = t.Add(time.Minute) {
		l := t.In(loc)
		if c.month&(1<<int(l.Month())) != 0 && c.dayMatches(l) && c.hour&(1<<l.Hour()) != 0 && c.minute&(1<<l.Minute()) != 0 {
			return t
		}
	}
}

func TestCronRejects(t *testing.T) {
	for _, spec := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "5-1 * * * *", "x * * * *"} {
		if _, err := parseCron(spec); err == nil {
			t.Errorf("parseCron(%q) succeeded", spec)
		}
	}
}

type tick struct{}

func (tick) Handle(context.Context) error { return nil }

type tagged struct{ Tags map[string]int }

func (tagged) Handle(context.Context) error { return nil }

type report struct{ Kind string }

func (report) Handle(context.Context) error { return nil }

func TestPeriodic(t *testing.T) {
	p := Every(time.Hour, tick{})
	if got := p.String(); got != "tick every 1h0m0s" {
		t.Fatalf("String() = %q", got)
	}
	ny, _ := time.LoadLocation("America/New_York")
	if p := Cron("@daily", report{Kind: "sales"}).In(ny); p.String() != "report @daily America/New_York" || p.Args() != `{"Kind":"sales"}` {
		t.Fatalf("String() = %q, Args() = %q", p.String(), p.Args())
	}
	from := time.Date(2026, 1, 1, 10, 20, 0, 0, time.UTC)
	if got := p.Next(from); !got.Equal(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("Next = %s", got)
	}
	for range 20 {
		p := Every(time.Hour, tagged{Tags: map[string]int{"a": 1, "b": 2, "c": 3, "d": 4, "e": 5}})
		if got := p.Key(); got != Every(time.Hour, tagged{Tags: map[string]int{"e": 5, "d": 4, "c": 3, "b": 2, "a": 1}}).Key() ||
			!strings.HasPrefix(got, "tagged every 1h0m0s ") || len(got) != len("tagged every 1h0m0s ")+16 {
			t.Fatalf("Key() = %q, want a stable bounded key", got)
		}
	}
	if got := Every(time.Hour, tick{}).Key(); got != "tick every 1h0m0s" {
		t.Fatalf("Key() = %q", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a schedule that never runs did not panic")
		}
	}()
	Cron("0 0 31 2 *", tick{})
}
