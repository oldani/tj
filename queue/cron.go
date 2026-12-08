package queue

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronSpec struct {
	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

var cronMacros = map[string]string{
	"@hourly":   "0 * * * *",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly":   "0 0 * * 0",
	"@monthly":  "0 0 1 * *",
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
}

var (
	monthNames = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	dayNames   = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
)

func parseCron(spec string) (*cronSpec, error) {
	if m, ok := cronMacros[strings.ToLower(strings.TrimSpace(spec))]; ok {
		spec = m
	}
	f := strings.Fields(spec)
	if len(f) != 5 {
		return nil, errors.New("want 5 fields (minute hour day-of-month month day-of-week) or a macro like @daily")
	}
	var c cronSpec
	var err error
	fields := []struct {
		name     string
		bits     *uint64
		star     *bool
		min, max int
		names    []string
	}{
		{"minute", &c.minute, nil, 0, 59, nil},
		{"hour", &c.hour, nil, 0, 23, nil},
		{"day of month", &c.dom, &c.domStar, 1, 31, nil},
		{"month", &c.month, nil, 1, 12, monthNames},
		{"day of week", &c.dow, &c.dowStar, 0, 7, dayNames},
	}
	for i, fd := range fields {
		var star bool
		if *fd.bits, star, err = parseField(f[i], fd.min, fd.max, fd.names); err != nil {
			return nil, fmt.Errorf("%s: %w", fd.name, err)
		}
		if fd.star != nil {
			*fd.star = star
		}
	}
	if c.dow&(1<<7) != 0 {
		c.dow = c.dow&^(1<<7) | 1
	}
	return &c, nil
}

func parseField(s string, lo, hi int, names []string) (bits uint64, star bool, err error) {
	star = strings.HasPrefix(s, "*")
	for part := range strings.SplitSeq(s, ",") {
		rng, step := part, 1
		if i := strings.IndexByte(part, '/'); i >= 0 {
			rng = part[:i]
			if step, err = strconv.Atoi(part[i+1:]); err != nil || step < 1 {
				return 0, false, fmt.Errorf("bad step in %q", part)
			}
		}
		var from, to int
		switch a, b, isRange := strings.Cut(rng, "-"); {
		case rng == "*":
			from, to = lo, hi
		case isRange:
			if from, err = cronValue(a, lo, names); err != nil {
				return 0, false, err
			}
			if to, err = cronValue(b, lo, names); err != nil {
				return 0, false, err
			}
		default:
			if from, err = cronValue(rng, lo, names); err != nil {
				return 0, false, err
			}
			to = from
			if step > 1 {
				to = hi
			}
		}
		if from < lo || to > hi || from > to {
			return 0, false, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := from; v <= to; v += step {
			bits |= 1 << v
		}
	}
	return bits, star, nil
}

func cronValue(s string, lo int, names []string) (int, error) {
	for i, n := range names {
		if strings.EqualFold(s, n) {
			return i + lo, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return v, nil
}

func (c *cronSpec) next(after time.Time, loc *time.Location) time.Time {
	t := after.In(loc)
	t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute()+1, 0, 0, loc)
	end := t.AddDate(5, 0, 0)
	for t.Before(end) {
		switch {
		case c.month&(1<<int(t.Month())) == 0:
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
		case !c.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
		case c.hour&(1<<t.Hour()) == 0:
			n := time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
			if !n.After(t) {
				n = t.Add(time.Hour)
			}
			t = n
		case c.minute&(1<<t.Minute()) == 0:
			t = t.Add(time.Minute)
		default:
			return t
		}
	}
	return time.Time{}
}

func (c *cronSpec) dayMatches(t time.Time) bool {
	dom := c.dom&(1<<t.Day()) != 0
	dow := c.dow&(1<<int(t.Weekday())) != 0
	if c.domStar || c.dowStar {
		return dom && dow
	}
	return dom || dow
}
