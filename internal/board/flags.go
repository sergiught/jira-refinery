package board

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

// LocalFlags returns the local quality flags for an issue, in fixed order.
func LocalFlags(i jira.Issue) []string {
	var f []string
	if i.Size == "" {
		f = append(f, "no_size")
	}
	if i.Priority == "" {
		f = append(f, "no_priority")
	}
	if descriptionEmpty(i.DescriptionADF) {
		f = append(f, "empty_description")
	}
	return f
}

// descriptionEmpty reports whether the ADF holds no node other than blank text.
func descriptionEmpty(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return true
	}
	return !hasContent(v, true)
}

// hasContent walks the tree: non-blank text, or any leaf node that is not a
// container (e.g. mention, inlineCard), counts as content.
func hasContent(v any, root bool) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if t, _ := m["type"].(string); t == "text" {
		s, _ := m["text"].(string)
		return strings.TrimSpace(s) != ""
	}
	children, _ := m["content"].([]any)
	if len(children) == 0 {
		t, _ := m["type"].(string)
		switch t {
		case "doc", "paragraph", "heading", "bulletList", "orderedList", "listItem", "blockquote", "":
			return false
		}
		return !root
	}
	for _, c := range children {
		if hasContent(c, false) {
			return true
		}
	}
	return false
}

type Row struct {
	Issue      jira.Issue
	Flags      []string
	Assessment *store.Assessment
	Stale      bool
	DraftID    int64
	HasEdit    bool

	StatusSince  *time.Time // nil = unknown
	DaysInStatus int        // working days
	Stuck        bool
	CycleDays    *int // working days, done issues with history only
}

func (r Row) Weak() bool {
	return len(r.Flags) > 0 || (r.Assessment != nil && r.Assessment.Verdict == "not_ready")
}

// AttentionRank orders rows by urgency: 0 blocked, 1 stuck, 2 not ready,
// 3 stale, 4 none. Drafts and done tickets never need attention.
func (r Row) AttentionRank() int {
	switch {
	case r.DraftID != 0:
		return 4
	case r.Issue.StatusCategory == "done":
		return 4
	case len(r.Issue.BlockedBy) > 0:
		return 0
	case r.Stuck:
		return 1
	case r.Assessment != nil && r.Assessment.Verdict == "not_ready":
		return 2
	case r.Stale:
		return 3
	}
	return 4
}

// NeedsAttention is true for blocked, stuck, not-ready or stale tickets.
func (r Row) NeedsAttention() bool {
	return r.DraftID == 0 && r.AttentionRank() < 4
}

type Health struct {
	Total, NotReady, Flagged, Assessed int
	Stale                              bool
}

func EpicHealth(rows []Row) Health {
	var h Health
	for _, r := range rows {
		if r.DraftID != 0 {
			continue
		}
		h.Total++
		if len(r.Flags) > 0 {
			h.Flagged++
		}
		if r.Assessment != nil {
			h.Assessed++
			if r.Assessment.Verdict == "not_ready" {
				h.NotReady++
			}
		}
		if r.Stale {
			h.Stale = true
		}
	}
	return h
}
