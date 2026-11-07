package jira

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type pagedMeta struct {
	StartAt int  `json:"startAt"`
	Total   int  `json:"total"`
	IsLast  bool `json:"isLast"`
}

func (p pagedMeta) done(n int) bool { return n == 0 || p.IsLast || p.StartAt+n >= p.Total }

// sizeKind maps a JIRA schema type to a SizeField Kind, or "" when unsupported.
func sizeKind(schemaType string) string {
	switch schemaType {
	case "option":
		return "select"
	case "string":
		return "text"
	case "number":
		return "number"
	}
	return ""
}

// SizeFieldCandidates lists custom fields that could serve as the size field.
// Names containing "point", "size" or "estimate" come first; each group is
// sorted by name.
func (c *Client) SizeFieldCandidates(ctx context.Context) ([]SizeField, error) {
	var fields []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Schema struct {
			Type string `json:"type"`
		} `json:"schema"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/api/3/field", nil, &fields); err != nil {
		return nil, err
	}
	likely := func(name string) bool {
		n := strings.ToLower(name)
		return strings.Contains(n, "point") || strings.Contains(n, "size") || strings.Contains(n, "estimate")
	}
	var out []SizeField
	for _, f := range fields {
		if kind := sizeKind(f.Schema.Type); kind != "" && strings.HasPrefix(f.ID, "customfield_") {
			out = append(out, SizeField{ID: f.ID, Name: f.Name, Kind: kind})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		li, lj := likely(out[i].Name), likely(out[j].Name)
		if li != lj {
			return li
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ResolveSizeField finds the size field by exact ID or by (case-insensitive) name.
func (c *Client) ResolveSizeField(ctx context.Context, nameOrID string) (SizeField, error) {
	var fields []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Schema struct {
			Type   string `json:"type"`
			Custom string `json:"custom"`
		} `json:"schema"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/api/3/field", nil, &fields); err != nil {
		return SizeField{}, err
	}
	match := -1
	var ids []string
	for i, f := range fields {
		if f.ID == nameOrID {
			match, ids = i, []string{f.ID}
			break
		}
	}
	if match < 0 {
		for i, f := range fields {
			if strings.EqualFold(f.Name, nameOrID) {
				match = i
				ids = append(ids, f.ID)
			}
		}
	}
	switch {
	case len(ids) == 0:
		return SizeField{}, fmt.Errorf("jira: size field %q not found", nameOrID)
	case len(ids) > 1:
		return SizeField{}, fmt.Errorf("jira: size field %q is ambiguous, matches %v; use the field ID", nameOrID, ids)
	}
	f := fields[match]
	kind := sizeKind(f.Schema.Type)
	if kind == "" {
		return SizeField{}, fmt.Errorf("jira: size field %s (%s) has unsupported type %q", f.ID, f.Name, f.Schema.Type)
	}
	return SizeField{ID: f.ID, Name: f.Name, Kind: kind}, nil
}

// CreateMeta lists the non-subtask issue types of a project with their allowed sizes and priorities.
func (c *Client) CreateMeta(ctx context.Context, projectKey string) (CreateMeta, error) {
	type typeRaw struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Subtask bool   `json:"subtask"`
	}
	var types []typeRaw
	base := "/rest/api/3/issue/createmeta/" + url.PathEscape(projectKey) + "/issuetypes"
	for startAt := 0; ; {
		var page struct {
			pagedMeta
			IssueTypes []typeRaw `json:"issueTypes"`
			Values     []typeRaw `json:"values"` // alternate key some Cloud responses use
		}
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?startAt=%d", base, startAt), nil, &page); err != nil {
			return CreateMeta{}, err
		}
		list := page.IssueTypes
		if list == nil {
			list = page.Values
		}
		types = append(types, list...)
		if page.done(len(list)) {
			break
		}
		startAt += len(page.IssueTypes)
	}
	var meta CreateMeta
	for _, t := range types {
		if t.Subtask {
			continue
		}
		itm := IssueTypeMeta{ID: t.ID, Name: t.Name}
		for startAt := 0; ; {
			type fieldRaw struct {
				FieldID       string `json:"fieldId"`
				AllowedValues []struct {
					Value string `json:"value"`
					Name  string `json:"name"`
				} `json:"allowedValues"`
			}
			var page struct {
				pagedMeta
				Fields  []fieldRaw `json:"fields"`
				Values  []fieldRaw `json:"values"` // alternate keys some Cloud responses use
				Results []fieldRaw `json:"results"`
			}
			path := fmt.Sprintf("%s/%s?startAt=%d", base, url.PathEscape(t.ID), startAt)
			if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
				return CreateMeta{}, err
			}
			list := page.Fields
			if list == nil {
				list = page.Values
			}
			if list == nil {
				list = page.Results
			}
			for _, f := range list {
				for _, av := range f.AllowedValues {
					switch {
					case f.FieldID == "priority":
						itm.Priorities = append(itm.Priorities, av.Name)
					case c.size.ID != "" && f.FieldID == c.size.ID:
						itm.Sizes = append(itm.Sizes, av.Value)
					}
				}
			}
			if page.done(len(list)) {
				break
			}
			startAt += len(list)
		}
		meta.IssueTypes = append(meta.IssueTypes, itm)
	}
	return meta, nil
}
