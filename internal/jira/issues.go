package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"

	"github.com/sergiught/jira-refinery/internal/adf"
)

type Comment struct {
	Author  string
	Created time.Time
	HTML    string // sanitized
}

// Link is an issue link. Direction is "outward" or "inward".
type Link struct{ Type, Direction, Key, Summary string }

type IssueDetail struct {
	Issue
	DescriptionHTML string // sanitized renderedFields.description
	Comments        []Comment
	Links           []Link
	Subtasks        []Issue
	BrowseURL       string
}

// IssueFields holds fields to write; nil pointer / empty ADF means not set.
type IssueFields struct {
	ProjectKey, IssueTypeID, ParentKey *string // ParentKey is also set by SetParent; project and type are create only
	Summary, Priority, Size            *string
	DescriptionADF                     json.RawMessage
}

var sanitizer = newSanitizer()

func newSanitizer() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.RequireNoReferrerOnFullyQualifiedLinks(true)
	// classes emitted by adf.ToHTML; nothing else may carry a class
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^panel panel--(info|note|tip|success|warning|error)$`)).OnElements("div")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^mention$`)).OnElements("span")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^language-[A-Za-z0-9_+-]+$`)).OnElements("code")
	return p
}

// bodyHTML renders ADF to sanitised HTML, falling back to JIRA's rendered
// HTML when the ADF is absent or has nodes adf.ToHTML cannot render.
func bodyHTML(adfDoc json.RawMessage, rendered string) string {
	if h, ok, err := adf.ToHTML(adfDoc); err == nil && ok {
		return sanitizer.Sanitize(h)
	}
	return sanitizer.Sanitize(rendered)
}

type linkedIssue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
	} `json:"fields"`
}

type detailFields struct {
	Comment struct {
		Comments []struct {
			Author struct {
				DisplayName string `json:"displayName"`
			} `json:"author"`
			Created string          `json:"created"`
			Body    json.RawMessage `json:"body"`
		} `json:"comments"`
	} `json:"comment"`
	IssueLinks []struct {
		Type struct {
			Name string `json:"name"`
		} `json:"type"`
		OutwardIssue *linkedIssue `json:"outwardIssue"`
		InwardIssue  *linkedIssue `json:"inwardIssue"`
	} `json:"issuelinks"`
	Subtasks []rawIssue `json:"subtasks"`
}

// Issue fetches the full detail of one issue.
func (c *Client) Issue(ctx context.Context, key string) (IssueDetail, error) {
	fields := append(c.searchFields(), "comment", "issuelinks", "subtasks")
	q := url.Values{"expand": {"renderedFields"}, "fields": {strings.Join(fields, ",")}}
	var resp struct {
		rawIssue
		RenderedFields struct {
			Description string `json:"description"`
			Comment     struct {
				Comments []struct {
					Body string `json:"body"`
				} `json:"comments"`
			} `json:"comment"`
		} `json:"renderedFields"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/api/3/issue/"+url.PathEscape(key)+"?"+q.Encode(), nil, &resp); err != nil {
		return IssueDetail{}, err
	}
	base, err := c.parseIssue(resp.rawIssue)
	if err != nil {
		return IssueDetail{}, err
	}
	var df detailFields
	if err := json.Unmarshal(resp.Fields, &df); err != nil {
		return IssueDetail{}, fmt.Errorf("jira: parse issue %s: %w", key, err)
	}
	d := IssueDetail{
		Issue:           base,
		DescriptionHTML: bodyHTML(base.DescriptionADF, resp.RenderedFields.Description),
		BrowseURL:       c.baseURL + "/browse/" + base.Key,
	}
	for i, cm := range df.Comment.Comments {
		com := Comment{Author: cm.Author.DisplayName}
		if cm.Created != "" {
			if com.Created, err = time.Parse(jiraTimeLayout, cm.Created); err != nil {
				return IssueDetail{}, fmt.Errorf("jira: parse issue %s comment created: %w", key, err)
			}
		}
		var rendered string
		if i < len(resp.RenderedFields.Comment.Comments) {
			rendered = resp.RenderedFields.Comment.Comments[i].Body
		}
		com.HTML = bodyHTML(cm.Body, rendered)
		d.Comments = append(d.Comments, com)
	}
	for _, l := range df.IssueLinks {
		switch {
		case l.OutwardIssue != nil:
			d.Links = append(d.Links, Link{l.Type.Name, "outward", l.OutwardIssue.Key, l.OutwardIssue.Fields.Summary})
		case l.InwardIssue != nil:
			d.Links = append(d.Links, Link{l.Type.Name, "inward", l.InwardIssue.Key, l.InwardIssue.Fields.Summary})
		}
	}
	for _, st := range df.Subtasks {
		is, err := c.parseIssue(st)
		if err != nil {
			return IssueDetail{}, err
		}
		d.Subtasks = append(d.Subtasks, is)
	}
	return d, nil
}

// fieldsPayload builds the "fields" object from the non-nil members of f.
func (c *Client) fieldsPayload(f IssueFields) (map[string]any, error) {
	m := map[string]any{}
	if f.ProjectKey != nil {
		m["project"] = map[string]string{"key": *f.ProjectKey}
	}
	if f.IssueTypeID != nil {
		m["issuetype"] = map[string]string{"id": *f.IssueTypeID}
	}
	if f.ParentKey != nil {
		m["parent"] = map[string]string{"key": *f.ParentKey}
	}
	if f.Summary != nil {
		m["summary"] = *f.Summary
	}
	if f.Priority != nil {
		m["priority"] = map[string]string{"name": *f.Priority}
	}
	if len(f.DescriptionADF) > 0 {
		m["description"] = f.DescriptionADF
	}
	if f.Size != nil {
		if c.size.ID == "" {
			return nil, fmt.Errorf("jira: size field not configured")
		}
		switch c.size.Kind {
		case "select":
			m[c.size.ID] = map[string]string{"value": *f.Size}
		case "number":
			n, err := strconv.ParseFloat(strings.TrimSpace(*f.Size), 64)
			if err != nil {
				return nil, fmt.Errorf("jira: size %q is not a number: %w", *f.Size, err)
			}
			m[c.size.ID] = n
		default:
			m[c.size.ID] = *f.Size
		}
	}
	return m, nil
}

// CreateIssue creates an issue and returns its key.
func (c *Client) CreateIssue(ctx context.Context, f IssueFields) (string, error) {
	fields, err := c.fieldsPayload(f)
	if err != nil {
		return "", err
	}
	var resp struct {
		Key string `json:"key"`
	}
	if err := c.do(ctx, http.MethodPost, "/rest/api/3/issue", map[string]any{"fields": fields}, &resp); err != nil {
		return "", err
	}
	return resp.Key, nil
}

// UpdateIssue writes only the non-nil fields of f.
func (c *Client) UpdateIssue(ctx context.Context, key string, f IssueFields) error {
	fields, err := c.fieldsPayload(f)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPut, "/rest/api/3/issue/"+url.PathEscape(key), map[string]any{"fields": fields}, nil)
}

// SetParent makes parentKey the parent of the issue key.
func (c *Client) SetParent(ctx context.Context, key, parentKey string) error {
	return c.UpdateIssue(ctx, key, IssueFields{ParentKey: &parentKey})
}
