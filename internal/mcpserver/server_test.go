package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/events"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
	"github.com/sergiught/jira-refinery/internal/store"
)

type env struct {
	svc *app.Service
	st  *store.Store
	hub *events.Hub
	srv *httptest.Server
}

func setup(t *testing.T) *env {
	t.Helper()
	fake, js := jiratest.NewServer(t)
	fake.Seed()
	c := jira.New(js.URL, "me@example.com", "tok", js.Client())
	sf, err := c.ResolveSizeField(context.Background(), "T-Shirt Size")
	if err != nil {
		t.Fatal(err)
	}
	c.SetSizeField(sf)
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hub := events.NewHub()
	svc := app.New(c, st, hub, app.Folders{Launch: "/tmp/folder"})
	srv := httptest.NewServer(Handler(svc, "tok"))
	t.Cleanup(srv.Close)
	return &env{svc, st, hub, srv}
}

func setupOpen(t *testing.T) *env {
	t.Helper()
	e := setup(t)
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	return e
}

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.srv.URL, HTTPClient: &http.Client{Transport: bearer{"tok"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func (e *env) call(t *testing.T, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := e.connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func text(r *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestRejectsMissingToken(t *testing.T) {
	e := setupOpen(t)
	for _, c := range [][2]string{{"POST", ""}, {"POST", "Bearer nope"}, {"GET", ""}, {"DELETE", ""}, {"OPTIONS", ""}} {
		auth := c[1]
		req, _ := http.NewRequest(c[0], e.srv.URL, strings.NewReader("{}"))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("auth %q: status = %d", auth, resp.StatusCode)
		}
	}
}

func TestListTools(t *testing.T) {
	e := setupOpen(t)
	res, err := e.connect(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range res.Tools {
		got[tl.Name] = true
	}
	for _, n := range []string{"get_epic", "get_ticket", "list_meta", "create_draft", "propose_edit"} {
		if !got[n] {
			t.Errorf("missing tool %s", n)
		}
	}
	if len(res.Tools) != 5 {
		t.Errorf("tools = %d", len(res.Tools))
	}
}

func TestGetEpic(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "get_epic", map[string]any{"key": "PAY-3"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if s := text(res); !strings.Contains(s, "PAY-12") || !strings.Contains(s, `"key":"PAY-3"`) {
		t.Fatalf("out = %s", s)
	}
	bad := e.call(t, "get_epic", map[string]any{"key": "NOPE-1"})
	if !bad.IsError || !strings.Contains(text(bad), "unknown epic") {
		t.Fatalf("bad = %v %s", bad.IsError, text(bad))
	}
	tk := e.call(t, "get_ticket", map[string]any{"key": "PAY-12"})
	if tk.IsError || !strings.Contains(text(tk), `"key":"PAY-12"`) {
		t.Fatalf("ticket = %s", text(tk))
	}
}

func TestCreateDraftViaTool(t *testing.T) {
	e := setupOpen(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	res := e.call(t, "create_draft", map[string]any{"epic_key": "PAY-3", "summary": "New thing", "description_md": "## Context\nx"})
	if res.IsError {
		t.Fatal(text(res))
	}
	ds, err := e.st.Drafts()
	if err != nil || len(ds) != 1 || ds[0].Summary != "New thing" {
		t.Fatalf("drafts = %+v %v", ds, err)
	}
	timeout := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == "draft.created" {
				return
			}
		case <-timeout:
			t.Fatal("no draft.created event")
		}
	}
}

func TestCreateDraftToolNoEpic(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "create_draft", map[string]any{"summary": "Loose", "description_md": "y"})
	if res.IsError {
		t.Fatal(text(res))
	}
	ds, err := e.st.Drafts()
	if err != nil || len(ds) != 1 || ds[0].EpicKey != "" || ds[0].ProjectKey != "PAY" {
		t.Fatalf("drafts = %+v %v", ds, err)
	}
}

func TestCreateDraftToolUnknownProject(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "create_draft", map[string]any{"summary": "x", "description_md": "y", "project_key": "ZZZ"})
	if !res.IsError {
		t.Fatal("expected tool error")
	}
}

func TestCreateDraftBadSizeIsToolError(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "create_draft", map[string]any{"epic_key": "PAY-3", "summary": "x", "description_md": "y", "size": "HUGE"})
	if !res.IsError || !strings.Contains(text(res), "XS, S, M, L, XL") {
		t.Fatalf("res = %v %s", res.IsError, text(res))
	}
}

func TestProposeEditViaTool(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "propose_edit", map[string]any{"ticket_key": "PAY-12", "summary": "Better title"})
	if res.IsError {
		t.Fatal(text(res))
	}
	ed, err := e.st.Edit("PAY-12")
	if err != nil || ed == nil || ed.Proposed.Summary == nil || *ed.Proposed.Summary != "Better title" {
		t.Fatalf("edit = %+v %v", ed, err)
	}
}

func TestDescriptionsReflectCurrentMeta(t *testing.T) {
	e := setup(t) // Handler built before the board is open
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	res, err := e.connect(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if tl.Name == "create_draft" {
			if !strings.Contains(tl.Description, "XL") || !strings.Contains(tl.Description, "High") {
				t.Fatalf("desc = %s", tl.Description)
			}
			return
		}
	}
	t.Fatal("no create_draft")
}

func TestEmptyTokenDeniesAll(t *testing.T) {
	e := setup(t)
	srv := httptest.NewServer(Handler(e.svc, ""))
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("{}"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestGetEpicExcludesDraftsAndShowsVerdict(t *testing.T) {
	e := setupOpen(t)
	if _, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "Unpushed zebra"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveAssessment(store.Assessment{IssueKey: "PAY-12", EpicKey: "PAY-3", Verdict: "not_ready", AssessedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s := text(e.call(t, "get_epic", map[string]any{"key": "PAY-3"}))
	if strings.Contains(s, "Unpushed zebra") {
		t.Fatalf("draft leaked: %s", s)
	}
	if !strings.Contains(s, `"verdict":"not_ready"`) {
		t.Fatalf("no verdict: %s", s)
	}
}

func TestBlankSummaryIsToolError(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "create_draft", map[string]any{"epic_key": "PAY-3", "summary": " ", "description_md": "y"})
	if !res.IsError || !strings.Contains(text(res), "summary is required") {
		t.Fatalf("res = %v %s", res.IsError, text(res))
	}
}

func TestGetTicketRejectsOffBoardKey(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "get_ticket", map[string]any{"key": "OTHER-1"})
	if !res.IsError || !strings.Contains(text(res), "not on the current board") {
		t.Fatalf("err=%v out=%s", res.IsError, text(res))
	}
	if res := e.call(t, "get_ticket", map[string]any{"key": "PAY-12"}); res.IsError {
		t.Fatal(text(res))
	}
}

func TestProposeEditRejectsOffBoardKey(t *testing.T) {
	e := setupOpen(t)
	res := e.call(t, "propose_edit", map[string]any{"ticket_key": "OTHER-1", "summary": "x"})
	if !res.IsError || !strings.Contains(text(res), "not on the current board") {
		t.Fatalf("err=%v out=%s", res.IsError, text(res))
	}
	if ed, _ := e.st.Edit("OTHER-1"); ed != nil {
		t.Fatal("edit saved for off-board key")
	}
}

func TestProposeEditRefusesWhenPendingEditExists(t *testing.T) {
	e := setupOpen(t)
	if res := e.call(t, "propose_edit", map[string]any{"ticket_key": "PAY-12", "summary": "First"}); res.IsError {
		t.Fatal(text(res))
	}
	res := e.call(t, "propose_edit", map[string]any{"ticket_key": "PAY-12", "summary": "Second"})
	if !res.IsError || !strings.Contains(text(res), "pending edit already exists") {
		t.Fatalf("err=%v out=%s", res.IsError, text(res))
	}
	ed, _ := e.st.Edit("PAY-12")
	if ed == nil || ed.Proposed.Summary == nil || *ed.Proposed.Summary != "First" {
		t.Fatalf("%+v", ed)
	}
}

func TestProposeEditConcurrentOnlyOneWins(t *testing.T) {
	e := setupOpen(t)
	const n = 8
	sessions := make([]*mcp.ClientSession, n)
	for i := range sessions {
		sessions[i] = e.connect(t)
	}
	results := make([]*mcp.CallToolResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = sessions[i].CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "propose_edit",
				Arguments: map[string]any{"ticket_key": "PAY-12", "summary": fmt.Sprintf("Summary %d", i)},
			})
		}()
	}
	wg.Wait()
	wins := 0
	for i, res := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if !res.IsError {
			wins++
		} else if !strings.Contains(text(res), "pending edit already exists") {
			t.Errorf("unexpected error: %s", text(res))
		}
	}
	if wins != 1 {
		t.Fatalf("wins=%d, want 1", wins)
	}
	if ed, _ := e.st.Edit("PAY-12"); ed == nil {
		t.Fatal("no edit stored")
	}
}

func TestCreateDraftRejectsOversizedFields(t *testing.T) {
	e := setupOpen(t)
	long := func(n int) string { return strings.Repeat("a", n) }
	for name, args := range map[string]map[string]any{
		"summary":     {"epic_key": "PAY-3", "summary": long(256), "description_md": "d"},
		"description": {"epic_key": "PAY-3", "summary": "ok", "description_md": long(32*1024 + 1)},
	} {
		if res := e.call(t, "create_draft", args); !res.IsError {
			t.Errorf("%s: oversized accepted", name)
		}
	}
	if res := e.call(t, "propose_edit", map[string]any{"ticket_key": "PAY-12", "summary": long(256)}); !res.IsError {
		t.Error("propose_edit oversized summary accepted")
	}
	if res := e.call(t, "propose_edit", map[string]any{"ticket_key": "PAY-12", "description_md": long(32*1024 + 1)}); !res.IsError {
		t.Error("propose_edit oversized description accepted")
	}
	if res := e.call(t, "create_draft", map[string]any{"epic_key": "PAY-3", "summary": long(255), "description_md": long(32 * 1024)}); res.IsError {
		t.Errorf("limit-sized fields rejected: %s", text(res))
	}
}

func TestMCPBodyLimit(t *testing.T) {
	e := setupOpen(t)
	req, _ := http.NewRequest("POST", e.srv.URL, strings.NewReader(strings.Repeat("a", maxMCPBody+1)))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
