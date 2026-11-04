package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

const changelogChunk = 1000

// StatusChange is one transition of an issue's status.
type StatusChange struct {
	At       time.Time
	From, To string
}

// jiraTime unmarshals a JIRA time given as a string or as epoch milliseconds.
type jiraTime struct{ time.Time }

func (t *jiraTime) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
			t.Time = time.UnixMilli(ms)
			return nil
		}
		p, err := time.Parse(jiraTimeLayout, s)
		t.Time = p
		return err
	}
	var ms int64
	if err := json.Unmarshal(b, &ms); err != nil {
		return err
	}
	t.Time = time.UnixMilli(ms)
	return nil
}

type changelogItem struct {
	Field      string `json:"field"`
	FromString string `json:"fromString"`
	ToString   string `json:"toString"`
}

type changelogEntry struct {
	Created jiraTime        `json:"created"`
	Items   []changelogItem `json:"items"`
}

func (e changelogEntry) statusChanges() []StatusChange {
	var out []StatusChange
	for _, it := range e.Items {
		if it.Field == "status" {
			out = append(out, StatusChange{At: e.Created.Time, From: it.FromString, To: it.ToString})
		}
	}
	return out
}

// StatusHistory returns each issue's status transitions, oldest first, keyed
// by issue key. Issues without transitions are absent. It uses the bulk
// changelog endpoint and falls back to one request series per issue when the
// bulk endpoint is missing or its response cannot be parsed.
func (c *Client) StatusHistory(ctx context.Context, issues []Issue) (map[string][]StatusChange, error) {
	out := map[string][]StatusChange{}
	if len(issues) == 0 {
		return out, nil
	}
	err := c.bulkStatusHistory(ctx, issues, out)
	var ae *APIError
	var se *json.SyntaxError
	var ue *json.UnmarshalTypeError
	if err != nil && (errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed) ||
		errors.As(err, &se) || errors.As(err, &ue)) {
		out = map[string][]StatusChange{}
		err = c.perIssueStatusHistory(ctx, issues, out)
	}
	if err != nil {
		return nil, err
	}
	for _, h := range out {
		sort.SliceStable(h, func(a, b int) bool { return h[a].At.Before(h[b].At) })
	}
	return out, nil
}

func (c *Client) bulkStatusHistory(ctx context.Context, issues []Issue, out map[string][]StatusChange) error {
	keyByID := make(map[string]string, len(issues))
	for _, is := range issues {
		keyByID[is.ID] = is.Key
	}
	for start := 0; start < len(issues); start += changelogChunk {
		ids := make([]string, 0, changelogChunk)
		for _, is := range issues[start:min(start+changelogChunk, len(issues))] {
			ids = append(ids, is.ID)
		}
		token := ""
		for {
			req := map[string]any{"issueIdsOrKeys": ids, "fieldIds": []string{"status"}, "maxResults": 1000}
			if token != "" {
				req["nextPageToken"] = token
			}
			var resp struct {
				IssueChangeLogs []struct {
					IssueID         string           `json:"issueId"`
					ChangeHistories []changelogEntry `json:"changeHistories"`
				} `json:"issueChangeLogs"`
				NextPageToken string `json:"nextPageToken"`
			}
			if err := c.do(ctx, http.MethodPost, "/rest/api/3/changelog/bulkfetch", req, &resp); err != nil {
				return err
			}
			for _, l := range resp.IssueChangeLogs {
				key, ok := keyByID[l.IssueID]
				if !ok {
					continue
				}
				for _, h := range l.ChangeHistories {
					out[key] = append(out[key], h.statusChanges()...)
				}
			}
			if resp.NextPageToken == "" {
				break
			}
			token = resp.NextPageToken
		}
	}
	return nil
}

func (c *Client) perIssueStatusHistory(ctx context.Context, issues []Issue, out map[string][]StatusChange) error {
	for _, is := range issues {
		for startAt := 0; ; {
			var resp struct {
				Values []changelogEntry `json:"values"`
				IsLast bool             `json:"isLast"`
				Total  int              `json:"total"`
			}
			path := fmt.Sprintf("/rest/api/3/issue/%s/changelog?startAt=%d&maxResults=100", url.PathEscape(is.Key), startAt)
			if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
				return err
			}
			for _, v := range resp.Values {
				out[is.Key] = append(out[is.Key], v.statusChanges()...)
			}
			startAt += len(resp.Values)
			if resp.IsLast || len(resp.Values) == 0 || startAt >= resp.Total {
				break
			}
		}
	}
	return nil
}
