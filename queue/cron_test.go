package queue

import (
	"context"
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

func TestCronRejects(t *testing.T) {
	for _, spec := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "5-1 * * * *", "x * * * *"} {
		if _, err := parseCron(spec); err == nil {
			t.Errorf("parseCron(%q) succeeded", spec)
		}
	}
}

type tick struct{}

func (tick) Handle(context.Context) error { return nil }

type report struct{ Kind string }

func (report) Handle(context.Context) error { return nil }

func TestPeriodic(t *testing.T) {
	p := Every(time.Hour, tick{})
	if got := p.String(); got != "tick every 1h0m0s" {
		t.Fatalf("String() = %q", got)
	}
	ny, _ := time.LoadLocation("America/New_York")
	if got := Cron("@daily", report{Kind: "sales"}).In(ny).String(); got != `report {"Kind":"sales"} @daily America/New_York` {
		t.Fatalf("String() = %q", got)
	}
	from := time.Date(2026, 1, 1, 10, 20, 0, 0, time.UTC)
	if got := p.Next(from); !got.Equal(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("Next = %s", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a schedule that never runs did not panic")
		}
	}()
	Cron("0 0 31 2 *", tick{})
}
