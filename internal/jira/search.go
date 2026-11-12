package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	jiraTimeLayout = "2006-01-02T15:04:05.000-0700"
	childChunk     = 50
)

type searchRequest struct {
	JQL           string   `json:"jql"`
	Fields        []string `json:"fields"`
	MaxResults    int      `json:"maxResults"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

type searchResponse struct {
	Issues        []rawIssue `json:"issues"`
	NextPageToken string     `json:"nextPageToken"`
	IsLast        bool       `json:"isLast"`
}

type rawIssue struct {
	ID     string          `json:"id"`
	Key    string          `json:"key"`
	Fields json.RawMessage `json:"fields"`
}

func (c *Client) searchFields() []string {
	f := []string{"summary", "issuetype", "status", "assignee", "priority", "parent", "project", "updated", "created", "issuelinks", "description", "labels"}
	if c.size.ID != "" {
		f = append(f, c.size.ID)
	}
	return f
}

// NoEpicLimit caps how many no-epic issues NoEpic fetches.
const NoEpicLimit = 500

// Search runs a JQL query, following nextPageToken until the end.
func (c *Client) Search(ctx context.Context, jql string) ([]Issue, error) {
	is, _, err := c.SearchN(ctx, jql, 0)
	return is, err
}

// SearchN is Search bounded to limit issues (0 means unbounded). truncated
// reports that more issues remained when the limit was reached.
func (c *Client) SearchN(ctx context.Context, jql string, limit int) ([]Issue, bool, error) {
	var out []Issue
	token := ""
	for {
		var resp searchResponse
		req := searchRequest{JQL: jql, Fields: c.searchFields(), MaxResults: 100, NextPageToken: token}
		if err := c.do(ctx, http.MethodPost, "/rest/api/3/search/jql", req, &resp); err != nil {
			return nil, false, err
		}
		for _, ri := range resp.Issues {
			is, err := c.parseIssue(ri)
			if err != nil {
				return nil, false, err
			}
			out = append(out, is)
		}
		last := resp.IsLast || resp.NextPageToken == ""
		if limit > 0 && len(out) >= limit {
			truncated := len(out) > limit || !last
			return out[:limit], truncated, nil
		}
		if last {
			return out, false, nil
		}
		token = resp.NextPageToken
	}
}

func (c *Client) Epics(ctx context.Context, projectKeys []string) ([]Issue, error) {
	if len(projectKeys) == 0 {
		return nil, nil
	}
	return c.Search(ctx, fmt.Sprintf("project in (%s) AND issuetype = Epic AND statusCategory != Done ORDER BY rank", strings.Join(projectKeys, ",")))
}

// NoEpic lists open, non-epic, non-subtask issues that have no parent within
// scope (a JQL clause such as "project in (A,B)" or "filter = 123"), at most
// limit of them. truncated reports that more existed.
func (c *Client) NoEpic(ctx context.Context, scope string, limit int) ([]Issue, bool, error) {
	if scope == "" {
		return nil, false, nil
	}
	// truncated means the search hit limit; the ParentKey filter below may still shorten the result.
	got, truncated, err := c.SearchN(ctx, scope+" AND parent is EMPTY AND issuetype != Epic AND issuetype not in subTaskIssueTypes() AND statusCategory != Done ORDER BY created DESC", limit)
	if err != nil {
		return nil, false, err
	}
	out := got[:0]
	for _, is := range got {
		if is.ParentKey == "" {
			out = append(out, is)
		}
	}
	return out, truncated, nil
}

func (c *Client) Children(ctx context.Context, epicKeys []string) ([]Issue, error) {
	return c.children(ctx, epicKeys, " AND statusCategory != Done")
}

// DoneChildren returns only the finished (status category Done) children of the epics.
func (c *Client) DoneChildren(ctx context.Context, epicKeys []string) ([]Issue, error) {
	return c.children(ctx, epicKeys, " AND statusCategory = Done")
}

func (c *Client) children(ctx context.Context, epicKeys []string, statusClause string) ([]Issue, error) {
	var out []Issue
	for start := 0; start < len(epicKeys); start += childChunk {
		end := min(start+childChunk, len(epicKeys))
		got, err := c.Search(ctx, fmt.Sprintf("parent in (%s) AND issuetype not in subTaskIssueTypes()%s ORDER BY rank", strings.Join(epicKeys[start:end], ","), statusClause))
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

func (c *Client) parseIssue(ri rawIssue) (Issue, error) {
	is := Issue{ID: ri.ID, Key: ri.Key}
	var s struct {
		Summary   string `json:"summary"`
		IssueType *struct {
			Name string `json:"name"`
		} `json:"issuetype"`
		Status *struct {
			Name           string `json:"name"`
			StatusCategory struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"status"`
		Assignee *struct {
			DisplayName string `json:"displayName"`
		} `json:"assignee"`
		Priority *struct {
			Name string `json:"name"`
		} `json:"priority"`
		Parent *struct {
			Key string `json:"key"`
		} `json:"parent"`
		Project *struct {
			Key string `json:"key"`
		} `json:"project"`
		Updated    string `json:"updated"`
		Created    string `json:"created"`
		IssueLinks []struct {
			Type struct {
				Name string `json:"name"`
			} `json:"type"`
			InwardIssue *struct {
				Key    string `json:"key"`
				Fields struct {
					Status struct {
						StatusCategory struct {
							Key string `json:"key"`
						} `json:"statusCategory"`
					} `json:"status"`
				} `json:"fields"`
			} `json:"inwardIssue"`
		} `json:"issuelinks"`
		Description json.RawMessage `json:"description"`
		Labels      []string        `json:"labels"`
	}
	if err := json.Unmarshal(ri.Fields, &s); err != nil {
		return Issue{}, fmt.Errorf("jira: parse issue %s: %w", ri.Key, err)
	}
	is.Summary = s.Summary
	is.Labels = s.Labels
	if s.IssueType != nil {
		is.IssueType = s.IssueType.Name
	}
	if s.Status != nil {
		is.Status = s.Status.Name
		is.StatusCategory = s.Status.StatusCategory.Key
	}
	if s.Assignee != nil {
		is.Assignee = s.Assignee.DisplayName
	}
	if s.Priority != nil {
		is.Priority = s.Priority.Name
	}
	if s.Parent != nil {
		is.ParentKey = s.Parent.Key
	}
	if s.Project != nil {
		is.ProjectKey = s.Project.Key
	}
	if s.Updated != "" {
		t, err := time.Parse(jiraTimeLayout, s.Updated)
		if err != nil {
			return Issue{}, fmt.Errorf("jira: parse issue %s updated: %w", ri.Key, err)
		}
		is.Updated = t
	}
	if s.Created != "" {
		t, err := time.Parse(jiraTimeLayout, s.Created)
		if err != nil {
			return Issue{}, fmt.Errorf("jira: parse issue %s created: %w", ri.Key, err)
		}
		is.Created = t
	}
	for _, l := range s.IssueLinks {
		if l.Type.Name == "Blocks" && l.InwardIssue != nil && l.InwardIssue.Fields.Status.StatusCategory.Key != "done" {
			is.BlockedBy = append(is.BlockedBy, l.InwardIssue.Key)
		}
	}
	if len(s.Description) > 0 && string(s.Description) != "null" {
		is.DescriptionADF = s.Description
	}
	if c.size.ID != "" {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(ri.Fields, &m); err != nil {
			return Issue{}, fmt.Errorf("jira: parse issue %s: %w", ri.Key, err)
		}
		is.Size = parseSize(m[c.size.ID])
	}
	return is, nil
}

// parseSize reads a select ({"value":..}), text ("..") or number size value.
func parseSize(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var obj struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Value
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var num float64
	if json.Unmarshal(raw, &num) == nil {
		return strconv.FormatFloat(num, 'f', -1, 64)
	}
	return ""
}
