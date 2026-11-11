// Package mcpserver exposes ticket tools to the locally spawned claude CLI over
// MCP Streamable HTTP. No tool writes to JIRA; they only touch local state.
package mcpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sergiught/jira-refinery/internal/adf"
	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/store"
)

const (
	maxSummaryLen     = 255
	maxDescriptionLen = 32 * 1024
	maxMCPBody        = 1 << 20
)

var (
	errUnknownTicket = errors.New("unknown ticket: not on the current board")
	errEditExists    = errors.New("a pending edit already exists for this ticket; the user must review or discard it first")
)

var strictPolicy = bluemonday.StrictPolicy()

type keyIn struct {
	Key string `json:"key" jsonschema:"JIRA issue key, e.g. PAY-12"`
}

type epicTicket struct {
	Key      string   `json:"key"`
	Summary  string   `json:"summary"`
	Priority string   `json:"priority"`
	Size     string   `json:"size"`
	Status   string   `json:"status"`
	Flags    []string `json:"flags"`
	Verdict  string   `json:"verdict"`
}

type epicOut struct {
	Key           string       `json:"key"`
	Summary       string       `json:"summary"`
	DescriptionMD string       `json:"description_md"`
	Tickets       []epicTicket `json:"tickets"`
}

type comment struct {
	Author string `json:"author"`
	Text   string `json:"text"`
}

type link struct {
	Type      string `json:"type"`
	Direction string `json:"direction"`
	Key       string `json:"key"`
	Summary   string `json:"summary"`
}

type ticketOut struct {
	Key           string    `json:"key"`
	Summary       string    `json:"summary"`
	Priority      string    `json:"priority"`
	Size          string    `json:"size"`
	Status        string    `json:"status"`
	DescriptionMD string    `json:"description_md"`
	Comments      []comment `json:"comments"`
	Links         []link    `json:"links"`
}

type metaIn struct{}

type issueType struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type metaOut struct {
	IssueTypes []issueType `json:"issue_types"`
	Sizes      []string    `json:"sizes"`
	Priorities []string    `json:"priorities"`
}

type draftIn struct {
	EpicKey       string  `json:"epic_key,omitempty"`
	ProjectKey    string  `json:"project_key,omitempty"`
	Summary       string  `json:"summary"`
	DescriptionMD string  `json:"description_md"`
	Priority      *string `json:"priority,omitempty"`
	Size          *string `json:"size,omitempty"`
	IssueTypeID   *string `json:"issue_type_id,omitempty"`
}

type draftOut struct {
	DraftID int64 `json:"draft_id"`
}

type editIn struct {
	TicketKey     string  `json:"ticket_key"`
	Summary       *string `json:"summary,omitempty"`
	DescriptionMD *string `json:"description_md,omitempty"`
	Priority      *string `json:"priority,omitempty"`
	Size          *string `json:"size,omitempty"`
}

type editOut struct {
	OK bool `json:"ok"`
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func allowed(label string, vals []string) string {
	if len(vals) == 0 {
		return label + ": call list_meta for the allowed values."
	}
	return fmt.Sprintf("Allowed %s: %s.", label, strings.Join(vals, ", "))
}

// Handler returns an http.Handler serving MCP Streamable HTTP. Requests without
// "Authorization: Bearer <token>" get 401.
func Handler(svc *app.Service, token string) http.Handler {
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return newServer(svc) },
		&mcp.StreamableHTTPOptions{SessionTimeout: 10 * time.Minute})
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if token == "" || subtle.ConstantTimeCompare(got, want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.MaxBytesHandler(mh, maxMCPBody).ServeHTTP(w, r)
	})
}

func newServer(svc *app.Service) *mcp.Server {
	meta := svc.Meta()
	const tmpl = "Write description_md as Markdown panels. Every ticket and epic description you write must use JIRA panels as GitHub-alert-style blockquotes: a blue Context panel (`> [!info]` then `> ## Context`, then the why, the where, and the deliverable to build; there is no separate Ask section) and a green acceptance panel (`> [!success]` then `> ## Acceptance criteria`, then a bullet list of verifiable statements). Add optional extra sections as further panels, e.g. `> [!note]` with `## Notes`, `> [!warning]` with `## Risks`; more sections are always allowed. Separate panels with a blank line; every line of a panel starts with `> `. "
	vals := allowed("sizes", meta.Sizes) + " " + allowed("priorities", meta.Priorities)

	s := mcp.NewServer(&mcp.Implementation{Name: "refinery", Version: "0.1.0"}, nil)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_epic",
		Description: "Read an epic: summary, description and its tickets (key, summary, priority, size, status, flags, readiness verdict). Excludes unpushed drafts.",
	},
		func(ctx context.Context, _ *mcp.CallToolRequest, in keyIn) (*mcp.CallToolResult, epicOut, error) {
			out, err := getEpic(svc, in.Key)
			return nil, out, err
		})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_ticket",
		Description: "Read one ticket: fields, description as markdown, plain-text comments and issue links.",
	},
		func(ctx context.Context, _ *mcp.CallToolRequest, in keyIn) (*mcp.CallToolResult, ticketOut, error) {
			if _, ok := svc.CachedIssue(in.Key); !ok {
				return nil, ticketOut{}, errUnknownTicket
			}
			out, err := getTicket(ctx, svc, in.Key)
			return nil, out, err
		})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_meta",
		Description: "List issue types, allowed sizes and allowed priorities.",
	},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ metaIn) (*mcp.CallToolResult, metaOut, error) {
			m := svc.Meta()
			out := metaOut{IssueTypes: []issueType{}, Sizes: nz(m.Sizes), Priorities: nz(m.Priorities)}
			for _, t := range svc.IssueTypes() {
				out.IssueTypes = append(out.IssueTypes, issueType{t.ID, t.Name})
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "create_draft",
		Description: "Create a local draft ticket under an epic (omit epic_key to create a ticket with no epic, in project_key or the board's first project) for the user to review and push. Does not write to JIRA. " + tmpl + vals,
	},
		func(ctx context.Context, _ *mcp.CallToolRequest, in draftIn) (*mcp.CallToolResult, draftOut, error) {
			if err := checkLens(in.Summary, in.DescriptionMD); err != nil {
				return nil, draftOut{}, err
			}
			id, err := svc.CreateDraft(store.Draft{
				EpicKey: in.EpicKey, ProjectKey: in.ProjectKey, Summary: in.Summary, DescriptionMD: in.DescriptionMD,
				Priority: deref(in.Priority), Size: deref(in.Size), IssueTypeID: deref(in.IssueTypeID),
			})
			return nil, draftOut{DraftID: id}, err
		})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "propose_edit",
		Description: "Propose an edit to an existing ticket for the user to review and push. Omitted fields stay unchanged. Does not write to JIRA. " + tmpl + vals,
	},
		func(ctx context.Context, _ *mcp.CallToolRequest, in editIn) (*mcp.CallToolResult, editOut, error) {
			if _, ok := svc.CachedIssue(in.TicketKey); !ok {
				return nil, editOut{}, errUnknownTicket
			}
			if err := checkLens(deref(in.Summary), deref(in.DescriptionMD)); err != nil {
				return nil, editOut{}, err
			}
			if ed, err := svc.Edit(in.TicketKey); err != nil {
				return nil, editOut{}, err
			} else if ed != nil {
				return nil, editOut{}, errEditExists
			}
			err := svc.ProposeEdit(ctx, in.TicketKey, store.EditFields{
				Summary: in.Summary, DescriptionMD: in.DescriptionMD, Priority: in.Priority, Size: in.Size,
			})
			return nil, editOut{OK: err == nil}, err
		})
	return s
}

func checkLens(summary, description string) error {
	if len(summary) > maxSummaryLen {
		return fmt.Errorf("%w: summary exceeds %d bytes", app.ErrValidation, maxSummaryLen)
	}
	if len(description) > maxDescriptionLen {
		return fmt.Errorf("%w: description_md exceeds %d bytes", app.ErrValidation, maxDescriptionLen)
	}
	return nil
}

func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func getEpic(svc *app.Service, key string) (epicOut, error) {
	eps, err := svc.Epics()
	if err != nil {
		return epicOut{}, err
	}
	for _, ev := range eps {
		if ev.Epic.Key != key {
			continue
		}
		md, _, err := adf.ToMarkdown(ev.Epic.DescriptionADF)
		if err != nil {
			return epicOut{}, err
		}
		rows, err := svc.EpicRows(key)
		if err != nil {
			return epicOut{}, err
		}
		out := epicOut{Key: key, Summary: ev.Epic.Summary, DescriptionMD: md, Tickets: []epicTicket{}}
		for _, r := range rows {
			if r.DraftID != 0 {
				continue
			}
			t := epicTicket{
				Key: r.Issue.Key, Summary: r.Issue.Summary, Priority: r.Issue.Priority,
				Size: r.Issue.Size, Status: r.Issue.Status, Flags: nz(r.Flags),
			}
			if r.Assessment != nil {
				t.Verdict = r.Assessment.Verdict
			}
			out.Tickets = append(out.Tickets, t)
		}
		return out, nil
	}
	return epicOut{}, errors.New("unknown epic " + key)
}

func getTicket(ctx context.Context, svc *app.Service, key string) (ticketOut, error) {
	v, err := svc.Ticket(ctx, key)
	if err != nil {
		return ticketOut{}, err
	}
	d := v.Detail
	out := ticketOut{
		Key: d.Key, Summary: d.Summary, Priority: d.Priority, Size: d.Size, Status: d.Status,
		DescriptionMD: v.Markdown, Comments: []comment{}, Links: []link{},
	}
	for _, c := range d.Comments {
		out.Comments = append(out.Comments, comment{c.Author, html.UnescapeString(strictPolicy.Sanitize(c.HTML))})
	}
	for _, l := range d.Links {
		out.Links = append(out.Links, link{l.Type, l.Direction, l.Key, l.Summary})
	}
	return out, nil
}
