package board

import (
	"sort"
	"strings"
	"time"
)

type Breakdown struct{ New, InProgress, Done int }

type StuckItem struct {
	Key, Summary, Status, Assignee string
	Days                           int
}

type BlockedItem struct {
	Key, Summary string
	BlockedBy    []string
}

type AssigneeLoad struct {
	Name       string
	InProgress int
}

type OldItem struct {
	Key, Summary string
	Created      time.Time
	Days         int
}

type Stats struct {
	Counts, Points Breakdown
	Unsized        int
	Stuck          []StuckItem
	Blocked        []BlockedItem
	ByAssignee     []AssigneeLoad
	CycleAvgDays   *float64
	CycleN         int
	OldestOpen     *OldItem
}

// SizePoints maps a t-shirt size (case-insensitive) to its weight.
func SizePoints(size string) (int, bool) {
	switch strings.ToUpper(size) {
	case "XS":
		return 1, true
	case "S":
		return 2, true
	case "M":
		return 3, true
	case "L":
		return 5, true
	case "XL":
		return 8, true
	}
	return 0, false
}

// EpicStats summarises the non-draft rows.
func EpicStats(rows []Row, now time.Time) Stats {
	s := Stats{Stuck: []StuckItem{}, Blocked: []BlockedItem{}, ByAssignee: []AssigneeLoad{}}
	load := map[string]int{}
	cycleSum, oldestAt := 0, time.Time{}
	for _, r := range rows {
		if r.DraftID != 0 {
			continue
		}
		is := r.Issue
		pts, sized := SizePoints(is.Size)
		if !sized {
			s.Unsized++
		}
		switch is.StatusCategory {
		case "new":
			s.Counts.New++
			s.Points.New += pts
		case "indeterminate":
			s.Counts.InProgress++
			s.Points.InProgress += pts
			name := is.Assignee
			if name == "" {
				name = "Unassigned"
			}
			load[name]++
		case "done":
			s.Counts.Done++
			s.Points.Done += pts
			if r.CycleDays != nil {
				cycleSum += *r.CycleDays
				s.CycleN++
			}
		}
		if r.Stuck {
			s.Stuck = append(s.Stuck, StuckItem{is.Key, is.Summary, is.Status, is.Assignee, r.DaysInStatus})
		}
		if len(is.BlockedBy) > 0 && is.StatusCategory != "done" {
			s.Blocked = append(s.Blocked, BlockedItem{is.Key, is.Summary, is.BlockedBy})
		}
		if is.StatusCategory != "done" && !is.Created.IsZero() && (s.OldestOpen == nil || is.Created.Before(oldestAt)) {
			oldestAt = is.Created
			s.OldestOpen = &OldItem{is.Key, is.Summary, is.Created, WorkDays(is.Created, now)}
		}
	}
	sort.Slice(s.Stuck, func(i, j int) bool {
		a, b := s.Stuck[i], s.Stuck[j]
		if a.Days != b.Days {
			return a.Days > b.Days
		}
		return a.Key < b.Key
	})
	for n, c := range load {
		s.ByAssignee = append(s.ByAssignee, AssigneeLoad{n, c})
	}
	sort.Slice(s.ByAssignee, func(i, j int) bool {
		a, b := s.ByAssignee[i], s.ByAssignee[j]
		if a.InProgress != b.InProgress {
			return a.InProgress > b.InProgress
		}
		return a.Name < b.Name
	})
	if s.CycleN > 0 {
		avg := float64(cycleSum) / float64(s.CycleN)
		s.CycleAvgDays = &avg
	}
	return s
}
