package board

import (
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira"
)

func TestWorkDays(t *testing.T) {
	z := time.FixedZone("X", 2*3600)
	mon := time.Date(2026, 11, 2, 9, 0, 0, 0, z)
	cases := []struct {
		name     string
		from, to time.Time
		want     int
	}{
		{"same day", mon, mon.Add(5 * time.Hour), 0},
		{"mon-tue", mon, mon.AddDate(0, 0, 1), 1},
		{"fri-mon", time.Date(2026, 11, 6, 23, 0, 0, 0, z), time.Date(2026, 11, 9, 9, 0, 0, 0, z), 1},
		{"sat-mon", time.Date(2026, 11, 7, 12, 0, 0, 0, z), time.Date(2026, 11, 9, 9, 0, 0, 0, z), 1},
		{"fri-fri", time.Date(2026, 11, 6, 12, 0, 0, 0, z), time.Date(2026, 11, 13, 12, 0, 0, 0, z), 5},
		{"two weeks", mon, mon.AddDate(0, 0, 14), 10},
		{"before", mon, mon.Add(-48 * time.Hour), 0},
	}
	for _, c := range cases {
		if got := WorkDays(c.from, c.to); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestDeriveTimingReentered(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	t1, t2, t3 := t0.Add(24*time.Hour), t0.Add(48*time.Hour), t0.Add(72*time.Hour)
	hist := []jira.StatusChange{{At: t1, From: "To Do", To: "Review"}, {At: t2, From: "Review", To: "In Progress"}, {At: t3, From: "In Progress", To: "Review"}}
	tm := DeriveTiming(jira.Issue{Status: "Review", StatusCategory: "indeterminate", Created: t0}, hist)
	if !tm.StatusSince.Equal(t3) || tm.CycleStart != nil || tm.CycleEnd != nil {
		t.Fatalf("%+v", tm)
	}
}

func TestDeriveTimingNoHistory(t *testing.T) {
	c := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	tm := DeriveTiming(jira.Issue{Status: "Done", StatusCategory: "done", Created: c}, nil)
	if !tm.StatusSince.Equal(c) || tm.CycleStart != nil || tm.CycleEnd != nil {
		t.Fatalf("%+v", tm)
	}
}

func TestDeriveTimingDoneCycle(t *testing.T) {
	c := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	a, b := c.Add(24*time.Hour), c.Add(96*time.Hour)
	hist := []jira.StatusChange{{At: a, From: "To Do", To: "In Progress"}, {At: b, From: "In Progress", To: "Done"}}
	tm := DeriveTiming(jira.Issue{Status: "Done", StatusCategory: "done", Created: c}, hist)
	if tm.CycleStart == nil || !tm.CycleStart.Equal(a) || tm.CycleEnd == nil || !tm.CycleEnd.Equal(b) {
		t.Fatalf("%+v", tm)
	}
	var r Row
	r.ApplyTiming(tm, b.Add(time.Hour))
	if r.CycleDays == nil || *r.CycleDays != WorkDays(a, b) {
		t.Fatalf("%v", r.CycleDays)
	}
}

func TestApplyTimingStuck(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC) // Friday
	check := func(cat string, since time.Time, want bool) {
		t.Helper()
		var r Row
		r.Issue.StatusCategory = cat
		r.ApplyTiming(Timing{StatusSince: since}, now)
		if r.Stuck != want {
			t.Errorf("%s since %v: stuck=%v want %v (days %d)", cat, since, r.Stuck, want, r.DaysInStatus)
		}
	}
	check("indeterminate", now.AddDate(0, 0, -8), true)  // 6 working days
	check("indeterminate", now.AddDate(0, 0, -7), false) // exactly 5
	check("new", now.AddDate(0, 0, -30), false)
	check("done", now.AddDate(0, 0, -30), false)
}

func TestPrevWorkdayStart(t *testing.T) {
	z := time.FixedZone("X", 2*3600)
	cases := []struct {
		name      string
		now, want time.Time
	}{
		{"tue", time.Date(2026, 11, 3, 15, 0, 0, 0, z), time.Date(2026, 11, 2, 0, 0, 0, 0, z)},
		{"tue midnight", time.Date(2026, 11, 3, 0, 0, 0, 0, z), time.Date(2026, 11, 2, 0, 0, 0, 0, z)},
		{"mon", time.Date(2026, 11, 2, 9, 0, 0, 0, z), time.Date(2026, 10, 30, 0, 0, 0, 0, z)},
		{"sun", time.Date(2026, 11, 8, 9, 0, 0, 0, z), time.Date(2026, 11, 6, 0, 0, 0, 0, z)},
		{"sat", time.Date(2026, 11, 7, 9, 0, 0, 0, z), time.Date(2026, 11, 6, 0, 0, 0, 0, z)},
	}
	for _, c := range cases {
		if got := PrevWorkdayStart(c.now); !got.Equal(c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
