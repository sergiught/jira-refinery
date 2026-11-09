// Package jira is a small client for the JIRA Cloud REST API.
package jira

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Board struct {
	ID   int
	Name string
	Type string
}

type Issue struct {
	ID, Key, Summary, IssueType, Status, StatusCategory, Assignee, Priority, Size, ParentKey, ProjectKey string
	Created                                                                                              time.Time
	Labels                                                                                               []string
	BlockedBy                                                                                            []string // keys of open issues blocking this one
	Updated                                                                                              time.Time
	DescriptionADF                                                                                       json.RawMessage // nil when empty
}

// SizeField describes the custom field holding the t-shirt size.
type SizeField struct {
	ID, Name string
	Kind     string // "select" | "text" | "number"
}

type CreateMeta struct {
	IssueTypes []IssueTypeMeta
}

type IssueTypeMeta struct {
	ID, Name   string
	Sizes      []string // allowed values, JIRA order
	Priorities []string
}

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("jira: HTTP %d: %s", e.Status, e.Body) }

// ErrUnauthorized is returned (wrapped) for HTTP 401 and 403.
var ErrUnauthorized = errors.New("jira: unauthorized")
