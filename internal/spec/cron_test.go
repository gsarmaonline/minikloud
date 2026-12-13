package spec

import (
	"testing"
	"time"
)

func TestCronNextAndGap(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		schedule string
		from     string
		next     string
		gap      time.Duration
	}{
		{"0 2 * * *", "2026-12-13T10:00:00Z", "2026-12-14T02:00:00Z", 24 * time.Hour},
		{"*/15 * * * *", "2026-12-13T10:07:00Z", "2026-12-13T10:15:00Z", 15 * time.Minute},
		{"0 3 * * 0", "2026-12-13T10:00:00Z", "2026-12-20T03:00:00Z", 7 * 24 * time.Hour}, // Sunday
		{"0 3 * * 7", "2026-12-13T10:00:00Z", "2026-12-20T03:00:00Z", 7 * 24 * time.Hour}, // 7 is Sunday too
		{"30 1 1 * *", "2026-12-13T10:00:00Z", "2027-01-01T01:30:00Z", 31 * 24 * time.Hour},
		{"0 0,12 * * *", "2026-12-13T10:00:00Z", "2026-12-13T12:00:00Z", 12 * time.Hour},
		{"0 9-17/4 * * 1-5", "2026-12-13T10:00:00Z", "2026-12-14T09:00:00Z", 64 * time.Hour}, // Fri 17:00 to Mon 09:00
	}
	for _, c := range cases {
		cr, ok := ParseCron(c.schedule)
		if !ok {
			t.Errorf("%q does not parse", c.schedule)
			continue
		}
		next, ok := cr.Next(at(c.from))
		if !ok || !next.Equal(at(c.next)) {
			t.Errorf("%q from %s: next %v, want %s", c.schedule, c.from, next, c.next)
		}
		gap, ok := cr.LongestGap(at(c.from))
		if !ok || gap != c.gap {
			t.Errorf("%q: gap %v, want %v", c.schedule, gap, c.gap)
		}
	}
	for _, bad := range []string{"", "* * * *", "61 * * * *", "* 24 * * *", "*/0 * * * *", "a * * * *", "5-2 * * * *", "* * 0 * *"} {
		if _, ok := ParseCron(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	// A schedule that cannot happen finds nothing instead of looping.
	if cr, ok := ParseCron("0 0 31 2 *"); ok {
		if _, ok := cr.Next(at("2026-12-13T10:00:00Z")); ok {
			t.Error("Feb 31 has a next run")
		}
	}
}
