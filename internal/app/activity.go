package app

import (
	"fmt"
	"time"

	"github.com/vacuumware/gitomat/internal/runstate"
)

// updatedAt is the last change of the run's status or stage, or else when it
// was queued.
func (r *run) updatedAt() time.Time {
	d := r.derivedFields()
	d.activityOnce.Do(func() {
		d.activity = runstate.LastActivity(r.events)
		if d.activity.IsZero() {
			d.activity = r.queued().TS
		}
		d.activity = d.activity.UTC()
	})
	return d.activity
}

// TimeAgo says how long before now t was, such as "just now", "3m ago",
// "2h ago", or "3d ago", and gives the date of anything a month or more old,
// such as "Dec 22", with the year if it is not that of now. A time in the
// future, as from a clock that is slightly off, is "just now". The zero time
// is "".
func TimeAgo(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
	t, now = t.UTC(), now.UTC()
	if t.Year() != now.Year() {
		return t.Format("Jan 2, 2006")
	}
	return t.Format("Jan 2")
}
