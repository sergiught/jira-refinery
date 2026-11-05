package board

import (
	"time"

	"github.com/sergiught/jira-refinery/internal/jira"
)

// StuckLimit is the number of working days in an in-progress status after
// which a ticket counts as stuck.
const StuckLimit = 5

// WorkDays counts Mon-Fri calendar dates d with date(from) < d <= date(now),
// in now's location. It is 0 when now is not after from.
func WorkDays(from, now time.Time) int {
	if !now.After(from) {
		return 0
	}
	loc := now.Location()
	y, m, d := from.In(loc).Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, loc)
	y, m, d = now.Date()
	end := time.Date(y, m, d, 0, 0, 0, 0, loc)
	n := 0
	for day := start.AddDate(0, 0, 1); !day.After(end); day = day.AddDate(0, 0, 1) {
		if wd := day.Weekday(); wd != time.Saturday && wd != time.Sunday {
			n++
		}
	}
	return n
}

// PrevWorkdayStart is local midnight at the start of the Mon-Fri day before
// now's date, skipping weekends.
func PrevWorkdayStart(now time.Time) time.Time {
	y, m, d := now.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, now.Location()).AddDate(0, 0, -1)
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		day = day.AddDate(0, 0, -1)
	}
	return day
}

type Timing struct {
	StatusSince          time.Time
	CycleStart, CycleEnd *time.Time
}

// DeriveTiming works out when an issue entered its current status and, for
// done issues with history, the span from its first change to that entry.
func DeriveTiming(is jira.Issue, hist []jira.StatusChange) Timing {
	t := Timing{StatusSince: is.Created}
	for _, h := range hist {
		if h.To == is.Status {
			t.StatusSince = h.At
		}
	}
	if is.StatusCategory == "done" && len(hist) > 0 {
		start, end := hist[0].At, t.StatusSince
		t.CycleStart, t.CycleEnd = &start, &end
	}
	return t
}

// ApplyTiming fills the row's time-in-status and cycle fields.
func (r *Row) ApplyTiming(t Timing, now time.Time) {
	since := t.StatusSince
	r.StatusSince = &since
	r.DaysInStatus = WorkDays(since, now)
	r.Stuck = r.Issue.StatusCategory == "indeterminate" && r.DaysInStatus > StuckLimit
	r.CycleDays = nil
	if t.CycleStart != nil && t.CycleEnd != nil {
		n := WorkDays(*t.CycleStart, *t.CycleEnd)
		r.CycleDays = &n
	}
}
