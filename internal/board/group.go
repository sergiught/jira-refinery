package board

import "sort"

type Group struct {
	Name string
	Rows []Row
}

// GroupRows groups rows by "priority", "size", "status" or "assignee"; any other value yields one "All" group.
func GroupRows(rows []Row, by string, order []string, weakOnly bool) []Group {
	var kept []Row
	for _, r := range rows {
		if weakOnly && r.DraftID == 0 && !r.Weak() {
			continue
		}
		kept = append(kept, r)
	}
	if by == "status" || by == "assignee" {
		return groupByStatusOrAssignee(kept, by)
	}
	if by != "priority" && by != "size" {
		if len(kept) == 0 {
			return nil
		}
		return []Group{{Name: "All", Rows: kept}}
	}
	byVal := map[string][]Row{}
	for _, r := range kept {
		v := r.Issue.Priority
		if by == "size" {
			v = r.Issue.Size
		}
		byVal[v] = append(byVal[v], r)
	}
	var out []Group
	seen := map[string]bool{}
	for _, v := range order {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		if rs := byVal[v]; len(rs) > 0 {
			out = append(out, Group{Name: v, Rows: rs})
		}
	}
	var extra []string
	for v := range byVal {
		if v != "" && !seen[v] {
			extra = append(extra, v)
		}
	}
	sort.Strings(extra)
	for _, v := range extra {
		out = append(out, Group{Name: v, Rows: byVal[v]})
	}
	if rs := byVal[""]; len(rs) > 0 {
		out = append(out, Group{Name: "No " + by, Rows: rs})
	}
	return out
}

func categoryRank(c string) int {
	switch c {
	case "new":
		return 0
	case "indeterminate":
		return 1
	case "done":
		return 2
	}
	return 3
}

// groupByStatusOrAssignee ignores the configured order; drafts trail.
func groupByStatusOrAssignee(rows []Row, by string) []Group {
	byName := map[string][]Row{}
	rank := map[string]int{}
	var drafts []Row
	for _, r := range rows {
		if r.DraftID != 0 {
			drafts = append(drafts, r)
			continue
		}
		n := r.Issue.Status
		if by == "assignee" {
			n = r.Issue.Assignee
			if n == "" {
				n = "Unassigned"
			}
		} else {
			rank[n] = categoryRank(r.Issue.StatusCategory)
		}
		byName[n] = append(byName[n], r)
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := names[i], names[j]
		if by == "assignee" {
			if (a == "Unassigned") != (b == "Unassigned") {
				return b == "Unassigned"
			}
		} else if rank[a] != rank[b] {
			return rank[a] < rank[b]
		}
		return a < b
	})
	var out []Group
	for _, n := range names {
		out = append(out, Group{Name: n, Rows: byName[n]})
	}
	if len(drafts) > 0 {
		out = append(out, Group{Name: "Drafts", Rows: drafts})
	}
	return out
}
