package board

import "sort"

type Group struct {
	Name string
	Rows []Row
}

// GroupRows groups rows by "priority" or "size"; any other value yields one "All" group.
func GroupRows(rows []Row, by string, order []string, weakOnly bool) []Group {
	var kept []Row
	for _, r := range rows {
		if weakOnly && r.DraftID == 0 && !r.Weak() {
			continue
		}
		kept = append(kept, r)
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
