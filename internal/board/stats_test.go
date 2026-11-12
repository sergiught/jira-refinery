package board

import (
	"reflect"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira"
)

func TestEpicStats(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	cd := 4
	d := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	rows := []Row{
		{DraftID: 1, Issue: jira.Issue{Key: "D", StatusCategory: "new", Size: "XL"}},
		{Issue: jira.Issue{Key: "A", StatusCategory: "new", Size: "XS", Created: d(30)}},
		{Issue: jira.Issue{Key: "B", StatusCategory: "indeterminate", Size: "M", Assignee: "Zed", Created: d(20)}, Stuck: true, DaysInStatus: 8},
		{Issue: jira.Issue{Key: "C", StatusCategory: "indeterminate", Size: "xl", Assignee: "Amy", Created: d(10)}, Stuck: true, DaysInStatus: 12},
		{Issue: jira.Issue{Key: "E", StatusCategory: "indeterminate", Size: "", Created: d(5), BlockedBy: []string{"X-1"}}},
		{Issue: jira.Issue{Key: "F", StatusCategory: "done", Size: "Huge", Created: d(50)}, CycleDays: &cd},
	}
	s := EpicStats(rows, now)
	if s.Counts != (Breakdown{1, 3, 1}) {
		t.Errorf("counts %+v", s.Counts)
	}
	if s.Points != (Breakdown{1, 11, 0}) {
		t.Errorf("points %+v", s.Points)
	}
	if s.Unsized != 2 {
		t.Errorf("unsized %d", s.Unsized)
	}
	var keys []string
	for _, x := range s.Stuck {
		keys = append(keys, x.Key)
	}
	if !reflect.DeepEqual(keys, []string{"C", "B"}) {
		t.Errorf("stuck %v", keys)
	}
	want := []AssigneeLoad{{"Amy", 1}, {"Unassigned", 1}, {"Zed", 1}}
	if !reflect.DeepEqual(s.ByAssignee, want) {
		t.Errorf("byAssignee %+v", s.ByAssignee)
	}
	if s.CycleAvgDays == nil || *s.CycleAvgDays != 4 || s.CycleN != 1 {
		t.Errorf("cycle %v %d", s.CycleAvgDays, s.CycleN)
	}
	if s.OldestOpen == nil || s.OldestOpen.Key != "A" {
		t.Errorf("oldest %+v", s.OldestOpen)
	}
	if len(s.Blocked) != 1 || s.Blocked[0].Key != "E" || s.Blocked[0].BlockedBy[0] != "X-1" {
		t.Errorf("blocked %+v", s.Blocked)
	}
}

func TestEpicStatsBlockedSkipsDone(t *testing.T) {
	rows := []Row{
		{Issue: jira.Issue{Key: "A", StatusCategory: "indeterminate", BlockedBy: []string{"X-1"}}},
		{Issue: jira.Issue{Key: "F", StatusCategory: "done", BlockedBy: []string{"X-2"}}},
	}
	s := EpicStats(rows, time.Now())
	if len(s.Blocked) != 1 || s.Blocked[0].Key != "A" {
		t.Errorf("blocked %+v", s.Blocked)
	}
}

func groupNames(g []Group) []string {
	var n []string
	for _, x := range g {
		n = append(n, x.Name)
	}
	return n
}

func TestGroupRowsStatus(t *testing.T) {
	mk := func(k, st, cat string) Row {
		return Row{Issue: jira.Issue{Key: k, Status: st, StatusCategory: cat}}
	}
	rows := []Row{mk("1", "Done", "done"), mk("2", "Review", "indeterminate"), mk("3", "Weird", "x"), mk("4", "To Do", "new"), mk("5", "Blocked", "indeterminate"), {DraftID: 9}}
	got := groupNames(GroupRows(rows, "status", []string{"ignored"}, false))
	want := []string{"To Do", "Blocked", "Review", "Done", "Weird", "Drafts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestGroupRowsAssignee(t *testing.T) {
	mk := func(k, a string) Row { return Row{Issue: jira.Issue{Key: k, Assignee: a}} }
	rows := []Row{mk("1", ""), mk("2", "Zed"), mk("3", "Amy"), {DraftID: 9}}
	got := groupNames(GroupRows(rows, "assignee", nil, false))
	want := []string{"Amy", "Zed", "Unassigned", "Drafts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
