package spec

import (
	"strconv"
	"strings"
	"time"
)

// cronSet is the values a field of a five-field cron expression allows.
type cronSet struct {
	has  [64]bool
	star bool
}

func parseCronField(f string, min, max int) (cronSet, bool) {
	var set cronSet
	if f == "*" {
		set.star = true
	}
	for _, part := range strings.Split(f, ",") {
		step := 1
		if body, s, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return set, false
			}
			step, part = n, body
		}
		lo, hi := min, max
		switch {
		case part == "*":
		case strings.Contains(part, "-"):
			a, b, _ := strings.Cut(part, "-")
			x, err1 := strconv.Atoi(a)
			y, err2 := strconv.Atoi(b)
			if err1 != nil || err2 != nil {
				return set, false
			}
			lo, hi = x, y
		default:
			x, err := strconv.Atoi(part)
			if err != nil {
				return set, false
			}
			lo = x
			if step == 1 {
				hi = x
			}
		}
		if lo < min || hi > max || lo > hi {
			return set, false
		}
		for v := lo; v <= hi; v += step {
			set.has[v] = true
		}
	}
	return set, true
}

// Cron is a parsed five-field cron expression, as the backup schedules are:
// minute, hour, day of month, month, day of week, in UTC.
type Cron struct {
	minute, hour, dom, month, dow cronSet
}

// ParseCron reads a schedule. It takes numbers, ranges, lists and steps, the
// forms validCron lets through, and no names.
func ParseCron(schedule string) (Cron, bool) {
	f := strings.Fields(schedule)
	if len(f) != 5 {
		return Cron{}, false
	}
	var c Cron
	var ok [5]bool
	c.minute, ok[0] = parseCronField(f[0], 0, 59)
	c.hour, ok[1] = parseCronField(f[1], 0, 23)
	c.dom, ok[2] = parseCronField(f[2], 1, 31)
	c.month, ok[3] = parseCronField(f[3], 1, 12)
	c.dow, ok[4] = parseCronField(f[4], 0, 7)
	for _, o := range ok {
		if !o {
			return Cron{}, false
		}
	}
	// 7 is Sunday too.
	if c.dow.has[7] {
		c.dow.has[0] = true
	}
	return c, true
}

func (c Cron) dayMatches(t time.Time) bool {
	dom, dow := c.dom.has[t.Day()], c.dow.has[int(t.Weekday())]
	// When both are restricted, either one is enough, as cron does it.
	if !c.dom.star && !c.dow.star {
		return dom || dow
	}
	return dom && dow
}

// Next is the first time after t the schedule runs, or false when it never
// does (within five years).
func (c Cron) Next(t time.Time) (time.Time, bool) {
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		switch {
		case !c.month.has[int(t.Month())]:
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case !c.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
		case !c.hour.has[t.Hour()]:
			t = t.Truncate(time.Hour).Add(time.Hour)
		case !c.minute.has[t.Minute()]:
			t = t.Add(time.Minute)
		default:
			return t, true
		}
	}
	return time.Time{}, false
}

// LongestGap is the longest wait between two runs of the schedule over its
// next week or so of runs (and at least three runs), which is how long it may
// be quiet without anything being wrong: a schedule for weekdays is quiet over
// a weekend.
func (c Cron) LongestGap(from time.Time) (time.Duration, bool) {
	first, ok := c.Next(from)
	if !ok {
		return 0, false
	}
	var longest time.Duration
	prev := first
	for i := 0; i < 20000; i++ {
		next, ok := c.Next(prev)
		if !ok {
			return 0, false
		}
		if g := next.Sub(prev); g > longest {
			longest = g
		}
		prev = next
		if i >= 2 && prev.Sub(first) >= 8*24*time.Hour {
			break
		}
	}
	return longest, true
}
