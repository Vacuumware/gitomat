package app

import (
	"testing"
	"time"
)

func TestTimeAgo(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		t    time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"now", now, "just now"},
		{"seconds", now.Add(-59 * time.Second), "just now"},
		{"future", now.Add(5 * time.Minute), "just now"},
		{"one minute", now.Add(-time.Minute), "1m ago"},
		{"minutes", now.Add(-3*time.Minute - 40*time.Second), "3m ago"},
		{"last minute of the hour", now.Add(-59*time.Minute - 59*time.Second), "59m ago"},
		{"one hour", now.Add(-time.Hour), "1h ago"},
		{"hours", now.Add(-2*time.Hour - 59*time.Minute), "2h ago"},
		{"last hour of the day", now.Add(-23*time.Hour - 59*time.Minute), "23h ago"},
		{"one day", now.Add(-24 * time.Hour), "1d ago"},
		{"days", now.Add(-3*24*time.Hour - 5*time.Hour), "3d ago"},
		{"last day of the month", now.Add(-30*24*time.Hour + time.Second), "29d ago"},
		{"a month", now.Add(-30 * 24 * time.Hour), "Nov 22"},
		{"other time zone", time.Date(2026, 10, 2, 1, 0, 0, 0, time.FixedZone("UTC+2", 2*3600)), "Oct 1"},
		{"earlier year", time.Date(2025, 12, 22, 2, 31, 46, 0, time.UTC), "Dec 22, 2025"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := TimeAgo(c.t, now); got != c.want {
				t.Errorf("TimeAgo(%s) = %q, want %q", c.t, got, c.want)
			}
		})
	}
}
