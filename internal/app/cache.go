package app

import (
	"time"

	"github.com/sergiught/jira-refinery/internal/board"
	"github.com/sergiught/jira-refinery/internal/jira"
)

const ticketTTL = 60 * time.Second

type ticketEntry struct {
	detail jira.IssueDetail
	at     time.Time
}

// cache is the board snapshot; Service.mu guards it.
type cache struct {
	boardID         int
	projects        []string
	epics           []jira.Issue
	children        map[string][]jira.Issue
	noEpic          []jira.Issue            // tickets with no parent, newest first
	noEpicErr       error                   // set when the no-epic search failed; the board still loads
	noEpicTruncated bool                    // the no-epic search hit its limit
	noEpicPending   bool                    // stage 2 has not landed yet
	done            map[string][]jira.Issue // finished children by epic key; never rows
	doneErr         error                   // set when stage 3 failed; board still loads
	donePending     bool                    // stage 3 has not landed yet
	loadSeq         uint64                  // identifies the load that owns this cache
	meta            jira.CreateMeta
	timings         map[string]board.Timing // by issue key; empty when history is unavailable
	tickets         map[string]ticketEntry

	// membership changes made while stage 2 is pending; nil when not pending
	noEpicRemoved, noEpicAdded map[string]bool
}

func (c *cache) hasEpic(key string) (jira.Issue, bool) {
	for _, e := range c.epics {
		if e.Key == key {
			return e, true
		}
	}
	return jira.Issue{}, false
}

func (c *cache) noEpicIndex(key string) int {
	for i := range c.noEpic {
		if c.noEpic[i].Key == key {
			return i
		}
	}
	return -1
}

func (c *cache) ticket(key string, now time.Time) (jira.IssueDetail, bool) {
	e, ok := c.tickets[key]
	if !ok || now.Sub(e.at) > ticketTTL {
		return jira.IssueDetail{}, false
	}
	return e.detail, true
}

// replaceIssue overwrites a cached issue (epic or child) in place.
func (c *cache) replaceIssue(is jira.Issue) {
	for i := range c.epics {
		if c.epics[i].Key == is.Key {
			c.epics[i] = is
		}
	}
	for _, rows := range c.children {
		for i := range rows {
			if rows[i].Key == is.Key {
				rows[i] = is
			}
		}
	}
	if i := c.noEpicIndex(is.Key); i >= 0 {
		c.noEpic[i] = is
	}
}
