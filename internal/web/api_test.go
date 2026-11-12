package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/claude/claudetest"
	"github.com/sergiught/jira-refinery/internal/events"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
	"github.com/sergiught/jira-refinery/internal/mcpserver"
	"github.com/sergiught/jira-refinery/internal/store"
)

const (
	uiKey    = "ui-secret-key"
	mcpToken = "mcp-secret"
)

type env struct {
	fake *jiratest.Fake
	svc  *app.Service
	st   *store.Store
	hub  *events.Hub
	srv  *httptest.Server
	// ck is the auth cookie obtained by exchanging uiKey, as a browser would.
	ck *http.Cookie
}

func setup(t *testing.T) *env {
	t.Helper()
	return setupHome(t, "")
}

func setupHome(t *testing.T, home string) *env {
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
	svc := app.New(c, st, hub, app.Folders{Launch: "/tmp/folder", Home: home})
	t.Cleanup(svc.Close)
	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	srv.Config.Handler = NewServer(svc, hub, uiKey, port, mcpserver.Handler(svc, mcpToken))
	srv.Start()
	t.Cleanup(srv.Close)
	resp, err := noRedirect.Get(srv.URL + "/?key=" + uiKey)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		ck = c
	}
	if ck == nil {
		t.Fatal("no auth cookie issued")
	}
	return &env{fake, svc, st, hub, srv, ck}
}

func (e *env) open(t *testing.T) {
	t.Helper()
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		pending, _ := e.svc.NoEpicStatus()
		if donePending, _ := e.svc.DoneStatus(); !pending && !donePending {
			return
		}
	}
	t.Fatal("no-epic or done stage did not finish")
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type opt func(*http.Request)

func withoutCookie(r *http.Request) { r.Header.Del("Cookie") }
func header(k, v string) opt        { return func(r *http.Request) { r.Header.Set(k, v) } }
func host(h string) opt             { return func(r *http.Request) { r.Host = h } }

// response is a fully-read http.Response; do closes the body before returning.
type response struct{ *http.Response }

// do sends a request with the auth cookie by default.
func (e *env) do(t *testing.T, method, path, body string, opts ...opt) (response, string) {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(e.ck)
	for _, o := range opts {
		o(req)
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return response{resp}, string(b)
}

func TestAuthCookieFlow(t *testing.T) {
	e := setup(t)
	if resp, _ := e.do(t, "GET", "/", "", withoutCookie); resp.StatusCode != 401 {
		t.Fatalf("no cookie: %d", resp.StatusCode)
	}
	resp, body := e.do(t, "GET", "/", "", withoutCookie)
	if resp.StatusCode != 401 || strings.TrimSpace(body) != "Open refinery from the browser it launched, or restart with --no-open to print a sign-in link." {
		t.Fatalf("body = %q", body)
	}
	if resp, _ := e.do(t, "GET", "/api/epics", "", withoutCookie); resp.StatusCode != 401 {
		t.Fatalf("api no cookie: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "GET", "/?key="+uiKey, "", withoutCookie)
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("key: %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("location = %q", loc)
	}
	wantName := "refinery-" + strconv.Itoa(e.srv.Listener.Addr().(*net.TCPAddr).Port)
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == wantName {
			ck = c
		}
	}
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" {
		t.Fatalf("cookie = %+v", ck)
	}
	if len(ck.Value) != 64 || strings.Trim(ck.Value, "0123456789abcdef") != "" || ck.Value == uiKey {
		t.Fatalf("cookie value %q must be 64 hex chars and not the key", ck.Value)
	}
	// The printed key is not itself a valid cookie value.
	if resp, _ := e.do(t, "GET", "/api/epics", "", withoutCookie, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: wantName, Value: uiKey}) }); resp.StatusCode != 401 {
		t.Fatalf("key as cookie: %d", resp.StatusCode)
	}
	// The key stays valid for the whole run: a second browser can exchange it too.
	if resp, _ := e.do(t, "GET", "/?key="+uiKey, "", withoutCookie); resp.StatusCode != http.StatusFound || len(resp.Cookies()) != 1 {
		t.Fatalf("second exchange: %d", resp.StatusCode)
	}
	resp, body = e.do(t, "GET", "/", "")
	if resp.StatusCode != 200 || !strings.Contains(body, `<div id="app"`) {
		t.Fatalf("with cookie: %d %q", resp.StatusCode, body)
	}
	if strings.Contains(body, "<script>") {
		t.Fatal("inline script in index")
	}
}

func TestWrongKeyRejected(t *testing.T) {
	e := setup(t)
	resp, _ := e.do(t, "GET", "/?key=nope", "", withoutCookie)
	if resp.StatusCode != 401 || len(resp.Cookies()) != 0 {
		t.Fatalf("status %d cookies %v", resp.StatusCode, resp.Cookies())
	}
	resp, _ = e.do(t, "GET", "/api/epics", "", header("Cookie", "refinery=wrong"))
	if resp.StatusCode != 401 {
		t.Fatalf("wrong cookie: %d", resp.StatusCode)
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	e := setup(t)
	resp, _ := e.do(t, "POST", "/api/refresh", "", header("Origin", "http://evil.com"))
	if resp.StatusCode != 403 {
		t.Fatalf("evil origin: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "POST", "/api/refresh", "", header("Origin", "http://"+strings.TrimPrefix(e.srv.URL, "http://")))
	if resp.StatusCode == 403 {
		t.Fatal("same-origin rejected")
	}
	// GET is not subject to the Origin check.
	if resp, _ := e.do(t, "GET", "/api/epics", "", header("Origin", "http://evil.com")); resp.StatusCode == 403 {
		t.Fatal("GET with foreign origin rejected")
	}
}

func TestWrongHostRejected(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/", "/api/epics", "/mcp"} {
		resp, _ := e.do(t, "GET", p, "", host("evil.com:80"))
		if resp.StatusCode != 403 {
			t.Fatalf("%s host evil.com: %d", p, resp.StatusCode)
		}
	}
	resp, _ := e.do(t, "GET", "/api/epics", "", host("localhost:1234"))
	if resp.StatusCode == 403 {
		t.Fatal("localhost rejected")
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := setup(t)
	want := "default-src 'self'; img-src 'self' data:; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	for _, p := range []string{"/", "/api/epics", "/nope"} {
		resp, _ := e.do(t, "GET", p, "", withoutCookie)
		if resp.Header.Get("Content-Security-Policy") != want ||
			resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
			resp.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("%s headers: %v", p, resp.Header)
		}
	}
}

func TestEpicsAndTickets(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "GET", "/api/epics", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "PAY-1") || !strings.Contains(body, "PAY-3") {
		t.Fatalf("epics: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/epics/PAY-3/tickets?group=priority", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "PAY-12") {
		t.Fatalf("tickets: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/tickets/PAY-12", "")
	if resp.StatusCode != 200 || !strings.Contains(body, "PAY-12") {
		t.Fatalf("ticket: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/meta", "")
	var meta struct {
		IssueTypes []any    `json:"issue_types"`
		Sizes      []string `json:"sizes"`
		Priorities []string `json:"priorities"`
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &meta) != nil || len(meta.Sizes) == 0 || len(meta.IssueTypes) == 0 {
		t.Fatalf("meta: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/info", "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"home":"`) || strings.Contains(body, `"folder"`) {
		t.Fatalf("info: %d %s", resp.StatusCode, body)
	}
}

func TestErrorMapping(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, _ := e.do(t, "GET", "/api/drafts/999", ""); resp.StatusCode != 404 {
		t.Fatalf("missing draft: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/chat", `{not json`); resp.StatusCode != 400 {
		t.Fatalf("bad json: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "PUT", "/api/drafts/abc", `{}`); resp.StatusCode != 400 {
		t.Fatalf("bad id: %d", resp.StatusCode)
	}
	big := `{"selection":"epic:PAY-1","message":"` + strings.Repeat("a", 2<<20) + `"}`
	if resp, _ := e.do(t, "POST", "/api/chat", big); resp.StatusCode != 400 && resp.StatusCode != 413 {
		t.Fatalf("big body: %d", resp.StatusCode)
	}
	e.fake.FailAll(401)
	resp, body := e.do(t, "GET", "/api/info", "")
	if resp.StatusCode != 502 || !strings.Contains(body, `"code":"jira_auth"`) {
		t.Fatalf("jira auth: %d %s", resp.StatusCode, body)
	}
}

func TestDraftCRUD(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "s", DescriptionMD: "## Context\nc"})
	if err != nil {
		t.Fatal(err)
	}
	p := "/api/drafts/" + itoa(id)
	resp, body := e.do(t, "GET", p, "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"s"`) {
		t.Fatalf("get: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "PUT", p, `{"ID":999,"EpicKey":"PAY-3","Summary":"changed"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	d, _ := e.svc.Draft(id)
	if d == nil || d.Summary != "changed" {
		t.Fatalf("draft = %+v", d)
	}
	if resp, _ := e.do(t, "DELETE", p, ""); resp.StatusCode != 200 {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", p, ""); resp.StatusCode != 404 {
		t.Fatalf("after delete: %d", resp.StatusCode)
	}
}

func itoa(i int64) string { b, _ := json.Marshal(i); return string(b) }

func TestPushEditStaleReturns409Code(t *testing.T) {
	e := setup(t)
	e.open(t)
	s := "Renamed"
	if err := e.svc.ProposeEdit(context.Background(), "PAY-12", store.EditFields{Summary: &s}, true); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() { e.fake.Issues["PAY-12"].Updated = e.fake.Issues["PAY-12"].Updated.Add(time.Hour) })
	resp, body := e.do(t, "POST", "/api/edits/PAY-12/push", `{}`)
	if resp.StatusCode != 409 || !strings.Contains(body, `"code":"stale"`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/edits/PAY-12/push", `{"accept_stale":true}`)
	if resp.StatusCode != 200 {
		t.Fatalf("accept: %d %s", resp.StatusCode, body)
	}
}

func TestPushEditLossyReturns409WithUnsupported(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-12"].Description = json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"fancyWidget","content":[]}]}`)
	})
	e.open(t)
	md := "new body"
	if err := e.svc.ProposeEdit(context.Background(), "PAY-12", store.EditFields{DescriptionMD: &md}, true); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "POST", "/api/edits/PAY-12/push", `{}`)
	var out struct {
		Code        string
		Unsupported []string
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 409 || out.Code != "lossy" || len(out.Unsupported) != 1 || out.Unsupported[0] != "fancyWidget" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/edits/PAY-12/push", `{"accept_loss":true}`); resp.StatusCode != 200 {
		t.Fatalf("accept: %d %s", resp.StatusCode, body)
	}
}

type blockRunner struct{ release chan struct{} }

func (b *blockRunner) Run(ctx context.Context, _ claude.Request, _ func(claude.Event)) (claude.Result, error) {
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return claude.Result{}, nil
}

func TestChatBusy409(t *testing.T) {
	e := setup(t)
	e.open(t)
	br := &blockRunner{release: make(chan struct{})}
	e.svc.SetRunner(br)
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(br.release) }) })
	body := `{"selection":"epic:PAY-1","message":"hi"}`
	if resp, b := e.do(t, "POST", "/api/chat", body); resp.StatusCode != 202 {
		t.Fatalf("first: %d %s", resp.StatusCode, b)
	}
	if resp, b := e.do(t, "POST", "/api/chat", body); resp.StatusCode != 409 {
		t.Fatalf("second: %d %s", resp.StatusCode, b)
	}
	once.Do(func() { close(br.release) })
}

func TestSSEDeliversEvent(t *testing.T) {
	e := setup(t)
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/events", nil)
	req.AddCookie(e.ck)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("headers %v", resp.Header)
	}
	e.hub.Publish(events.Event{Type: "draft.created", Data: map[string]any{"id": 7}})
	sc := bufio.NewScanner(resp.Body)
	var lines []string
	for sc.Scan() && len(lines) < 2 {
		lines = append(lines, sc.Text())
	}
	if len(lines) < 2 || lines[0] != "event: draft.created" || lines[1] != `data: {"id":7}` {
		t.Fatalf("lines = %q", lines)
	}
}

func TestSSEPing(t *testing.T) {
	old := pingInterval
	pingInterval = 20 * time.Millisecond
	t.Cleanup(func() { pingInterval = old })
	e := setup(t)
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/events", nil)
	req.AddCookie(e.ck)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() || sc.Text() != ": ping" {
		t.Fatalf("line = %q", sc.Text())
	}
}

func TestMCPRouteBypassesCookie(t *testing.T) {
	e := setup(t)
	// No bearer: the MCP handler itself answers 401.
	resp, _ := e.do(t, "POST", "/mcp", `{}`, withoutCookie)
	if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("no bearer: %d %v", resp.StatusCode, resp.Header)
	}
	// Bearer, no cookie: not stopped by the cookie check (the cookie-check 401 has no WWW-Authenticate).
	resp, _ = e.do(t, "POST", "/mcp", `{}`, withoutCookie, header("Authorization", "Bearer "+mcpToken))
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		t.Fatalf("with bearer: %d", resp.StatusCode)
	}
}

func TestChatCreatesDraftViaMCPEndToEnd(t *testing.T) {
	e := setup(t)
	e.open(t)
	sc := filepath.Join(t.TempDir(), "script.jsonl")
	lines := []string{
		`{"type":"system","subtype":"init","session_id":"sess-A"}`,
		`{"mcp_call":{"tool":"create_draft","args":{"epic_key":"PAY-3","summary":"Drafted by claude","description_md":"## Context\nc\n\n## Ask\na\n\n## Acceptance criteria\n- ok"}}}`,
		`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-A","result":"done","num_turns":1,"permission_denials":[]}`,
	}
	if err := os.WriteFile(sc, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKECLAUDE_SCRIPT", sc)
	mcpCfg, err := claude.WriteMCPConfig(t.TempDir(), e.srv.URL+"/mcp", mcpToken)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetRunner(&claude.Runner{
		Bin: claudetest.Build(t), Dir: t.TempDir(),
		MCPConfig:     mcpCfg,
		DenyReadPaths: []string{filepath.Join(t.TempDir(), "**")},
	})
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	e.fake.ResetRequests()
	if resp, b := e.do(t, "POST", "/api/chat", `{"selection":"epic:PAY-3","message":"draft something"}`); resp.StatusCode != 202 {
		t.Fatalf("chat: %d %s", resp.StatusCode, b)
	}
	deadline := time.After(20 * time.Second)
	var id int64
wait:
	for {
		select {
		case ev := <-ch:
			if ev.Type == "draft.created" {
				id = ev.Data.(map[string]any)["id"].(int64)
				break wait
			}
			if ev.Type == "chat.error" {
				t.Fatalf("chat.error: %v", ev.Data)
			}
		case <-deadline:
			t.Fatal("no draft.created event")
		}
	}
	d, err := e.st.Draft(id)
	if err != nil || d == nil || d.EpicKey != "PAY-3" || d.Summary != "Drafted by claude" {
		t.Fatalf("draft = %+v err=%v", d, err)
	}
	for _, r := range e.fake.Requests() {
		if (r.Method == "POST" || r.Method == "PUT") && strings.Contains(r.Path, "/issue") {
			t.Fatalf("JIRA write: %s %s", r.Method, r.Path)
		}
	}
}

func TestValidKeyAlwaysRedirectsEvenWithCookie(t *testing.T) {
	e := setup(t)
	resp, _ := e.do(t, "GET", "/?key="+uiKey, "")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("status %d loc %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestOriginNullRejected(t *testing.T) {
	e := setup(t)
	if resp, _ := e.do(t, "POST", "/api/refresh", "", header("Origin", "null")); resp.StatusCode != 403 {
		t.Fatalf("Origin null: %d", resp.StatusCode)
	}
}

func TestPostWithoutOriginAllowed(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, b := e.do(t, "POST", "/api/refresh", ""); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestStaticServing(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/", "/static/"} {
		resp, body := e.do(t, "GET", p, "")
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(body, `id="app"`) {
			t.Fatalf("%s: %d %q %q", p, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
	}
}

func TestWriteErrJiraRejected(t *testing.T) {
	err := fmt.Errorf("push PAY-1: %w", &jira.APIError{Status: 400, Body: `{"errors":{"description":"INVALID_INPUT"}}`})
	rec := httptest.NewRecorder()
	writeErr(rec, err)
	body := rec.Body.String()
	if rec.Code != 502 || !strings.Contains(body, `"code":"jira_rejected"`) || !strings.Contains(body, "INVALID_INPUT") {
		t.Fatalf("got %d %s", rec.Code, body)
	}
	rec = httptest.NewRecorder()
	writeErr(rec, fmt.Errorf("x: %w", &jira.APIError{Status: 500, Body: "boom"}))
	if rec.Code != 500 {
		t.Fatalf("5xx: got %d", rec.Code)
	}
}

func TestAssessIssueEndpoint(t *testing.T) {
	e := setup(t)
	e.open(t)
	br := &blockRunner{release: make(chan struct{})}
	e.svc.SetRunner(br)
	t.Cleanup(func() { close(br.release) })
	if resp, b := e.do(t, "POST", "/api/assess", `{"issue":"NOPE-1"}`); resp.StatusCode != 404 {
		t.Fatalf("unknown: %d %s", resp.StatusCode, b)
	}
	if resp, b := e.do(t, "POST", "/api/assess", `{"issue":"PAY-12"}`); resp.StatusCode != 202 {
		t.Fatalf("known: %d %s", resp.StatusCode, b)
	}
	if resp, b := e.do(t, "POST", "/api/assess", `{"issue":"PAY-3"}`); resp.StatusCode != 409 {
		t.Fatalf("busy: %d %s", resp.StatusCode, b)
	}
}

func TestDraftCreateAPI(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "POST", "/api/drafts", `{"EpicKey":"PAY-3","Summary":"New one","DescriptionMD":"x"}`)
	if resp.StatusCode != 201 || !strings.Contains(body, `"id":`) {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	ds, err := e.st.Drafts()
	if err != nil || len(ds) != 1 || ds[0].Summary != "New one" || ds[0].EpicKey != "PAY-3" {
		t.Fatalf("drafts: %+v %v", ds, err)
	}
	if resp, body := e.do(t, "POST", "/api/drafts", `{"EpicKey":"PAY-3","Summary":"  "}`); resp.StatusCode != 400 {
		t.Fatalf("empty summary: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/drafts", `{"EpicKey":"NOPE-1","Summary":"s"}`); resp.StatusCode != 400 {
		t.Fatalf("unknown epic: %d %s", resp.StatusCode, body)
	}
}

func TestEpicStatsAPI(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "GET", "/api/epics/PAY-1/stats", "")
	var st struct{ Counts map[string]int }
	var raw map[string]any
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &st) != nil || st.Counts == nil || json.Unmarshal([]byte(body), &raw) != nil {
		t.Fatalf("stats: %d %s", resp.StatusCode, body)
	}
	if pending, ok := raw["DonePending"].(bool); !ok || pending {
		t.Fatalf("DonePending = %v in %s", raw["DonePending"], body)
	}
	if resp, body = e.do(t, "GET", "/api/epics/NOPE-1/stats", ""); resp.StatusCode != 404 {
		t.Fatalf("unknown: %d %s", resp.StatusCode, body)
	}
}

func TestStandupAPI(t *testing.T) {
	e := setup(t)
	e.open(t)
	br := &blockRunner{release: make(chan struct{})}
	e.svc.SetRunner(br)
	t.Cleanup(func() { close(br.release) })
	if resp, b := e.do(t, "POST", "/api/epics/NOPE-1/standup", ""); resp.StatusCode != 404 {
		t.Fatalf("unknown: %d %s", resp.StatusCode, b)
	}
	if resp, b := e.do(t, "POST", "/api/epics/PAY-1/standup", ""); resp.StatusCode != 202 {
		t.Fatalf("first: %d %s", resp.StatusCode, b)
	}
	if resp, b := e.do(t, "POST", "/api/epics/PAY-1/standup", ""); resp.StatusCode != 409 {
		t.Fatalf("busy: %d %s", resp.StatusCode, b)
	}
}

func TestSplitAPI(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.svc.SetRunner(splitRunner{})
	resp, body := e.do(t, "POST", "/api/tickets/PAY-12/split", "")
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var p app.SplitProposal
	if err := json.Unmarshal([]byte(body), &p); err != nil || len(p.Pieces) != 2 || p.TrimmedDescriptionMD != "t" {
		t.Fatalf("%v %+v", err, p)
	}
	if resp, body := e.do(t, "POST", "/api/tickets/PAY-1/split", ""); resp.StatusCode != 400 {
		t.Fatalf("no parent: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/tickets/PAY-17/split", ""); resp.StatusCode != 200 {
		t.Fatalf("no epic: %d %s", resp.StatusCode, body)
	}
}

type splitRunner struct{}

func (splitRunner) Run(context.Context, claude.Request, func(claude.Event)) (claude.Result, error) {
	return claude.Result{Structured: json.RawMessage(`{"pieces":[{"summary":"a","description_md":"x","size":""},{"summary":"b","description_md":"y","size":""}],"trimmed_description_md":"t","reason":"r"}`)}, nil
}

func TestProposeEditAPI(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, body := e.do(t, "POST", "/api/edits/PAY-12", `{"description_md":"Shorter."}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	ed, err := e.st.Edit("PAY-12")
	if err != nil || ed == nil || ed.Proposed.DescriptionMD == nil || *ed.Proposed.DescriptionMD != "Shorter." || ed.Proposed.Summary != nil {
		t.Fatalf("%v %+v", err, ed)
	}
	if resp, body := e.do(t, "POST", "/api/edits/PAY-13", `{"description_md":"  "}`); resp.StatusCode != 400 {
		t.Fatalf("empty: %d %s", resp.StatusCode, body)
	}
}

func TestProposeEditAPIKeepsPending(t *testing.T) {
	e := setup(t)
	e.open(t)
	sum := "Renamed"
	if err := e.svc.ProposeEdit(context.Background(), "PAY-12", store.EditFields{Summary: &sum}, true); err != nil {
		t.Fatal(err)
	}
	if resp, body := e.do(t, "POST", "/api/edits/PAY-12", `{"description_md":"Shorter."}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	ed, _ := e.st.Edit("PAY-12")
	if ed.Proposed.Summary == nil || *ed.Proposed.Summary != "Renamed" || ed.Proposed.DescriptionMD == nil || *ed.Proposed.DescriptionMD != "Shorter." {
		t.Fatalf("%+v", ed.Proposed)
	}
}

// emptySuggestRunner answers every batch with no suggestions.
type emptySuggestRunner struct{}

func (emptySuggestRunner) Run(context.Context, claude.Request, func(claude.Event)) (claude.Result, error) {
	return claude.Result{Structured: []byte(`{"suggestions":[]}`)}, nil
}

func TestNoEpicRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "GET", "/api/noepic", "")
	var out struct {
		Rows      []json.RawMessage
		Truncated bool
		Loading   bool
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Rows) != 6 || out.Truncated || out.Loading {
		t.Fatalf("noepic: %d %s", resp.StatusCode, body)
	}
}

func TestNoEpicRouteWhilePending(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	t.Cleanup(func() { e.fake.Mutate(func() { close(e.fake.NoEpicGate); e.fake.NoEpicGate = nil }) })
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(t, "GET", "/api/noepic", "")
	var out struct {
		Rows    []json.RawMessage
		Loading bool
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Rows) != 0 || !out.Loading {
		t.Fatalf("noepic while pending: %d %s", resp.StatusCode, body)
	}
}

func TestAttachRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "POST", "/api/noepic/attach", `{"keys":["PAY-17"],"epic":"PAY-1"}`)
	var out struct{ Added []string }
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &out) != nil || len(out.Added) != 1 || out.Added[0] != "PAY-17" {
		t.Fatalf("attach: %d %s", resp.StatusCode, body)
	}
}

func TestAttachRouteBadEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, body := e.do(t, "POST", "/api/noepic/attach", `{"keys":["PAY-17"],"epic":"NOPE-1"}`); resp.StatusCode != 400 {
		t.Fatalf("bad epic: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/noepic/attach", `{"keys":[],"epic":"PAY-1"}`); resp.StatusCode != 400 {
		t.Fatalf("no keys: %d %s", resp.StatusCode, body)
	}
}

func TestAssessKeysRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.svc.SetRunner(&blockRunner{release: make(chan struct{})})
	resp, body := e.do(t, "POST", "/api/assess", `{"keys":["PAY-17"]}`)
	if resp.StatusCode != 202 {
		t.Fatalf("assess keys: %d %s", resp.StatusCode, body)
	}
	_, body = e.do(t, "GET", "/api/assess/status", "")
	if !strings.Contains(body, `"_noepic"`) {
		t.Fatalf("status: %s", body)
	}
}

func TestSuggestRoutes(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.svc.SetRunner(emptySuggestRunner{})
	if resp, body := e.do(t, "POST", "/api/suggest", `{"keys":[]}`); resp.StatusCode != 400 {
		t.Fatalf("empty: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/suggest", `{"keys":["PAY-17","PAY-18"]}`); resp.StatusCode != 202 {
		t.Fatalf("suggest: %d %s", resp.StatusCode, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, body := e.do(t, "GET", "/api/suggest/status", "")
		var p struct{ State string }
		_ = json.Unmarshal([]byte(body), &p)
		if p.State == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("suggest never finished: %s", body)
		}
		time.Sleep(5 * time.Millisecond)
	}
	resp, body := e.do(t, "GET", "/api/suggestions", "")
	if resp.StatusCode != 200 || !strings.HasPrefix(body, "[") {
		t.Fatalf("suggestions: %d %s", resp.StatusCode, body)
	}
	if resp, _ := e.do(t, "POST", "/api/suggest/cancel", ""); resp.StatusCode != 200 {
		t.Fatalf("cancel: %d", resp.StatusCode)
	}
}

func TestSuggestionsEmptyIsArray(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "GET", "/api/suggestions", "")
	if resp.StatusCode != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty: %d %q", resp.StatusCode, body)
	}
}

func TestDismissSuggestionRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, _ := e.do(t, "DELETE", "/api/suggestions/abc", ""); resp.StatusCode != 400 {
		t.Fatalf("bad id: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "DELETE", "/api/suggestions/999", ""); resp.StatusCode != 404 {
		t.Fatalf("unknown id: %d", resp.StatusCode)
	}
}

func TestMetaHasProjects(t *testing.T) {
	e := setup(t)
	e.open(t)
	_, body := e.do(t, "GET", "/api/meta", "")
	var m struct {
		Projects   []string `json:"projects"`
		EpicTypeID string   `json:"epic_type_id"`
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil || len(m.Projects) != 1 || m.Projects[0] != "PAY" || m.EpicTypeID != "10000" {
		t.Fatalf("meta: %s", body)
	}
}

func TestPushEpicDraftPartialRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, body := e.do(t, "POST", "/api/noepic/attach", `{"keys":["PAY-17"],"epic":"PAY-1"}`); resp.StatusCode != 200 {
		t.Fatalf("attach: %d %s", resp.StatusCode, body)
	}
	resp, body := e.do(t, "POST", "/api/drafts", `{"Summary":"Epic","Kind":"epic","TicketKeys":["PAY-17","PAY-18"]}`)
	var c struct{ ID int64 }
	if resp.StatusCode != 201 || json.Unmarshal([]byte(body), &c) != nil {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/drafts/"+itoa(c.ID)+"/push", "")
	var out struct {
		Key     string
		Warning string
		Result  struct{ Dropped map[string]string }
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Key == "" || out.Warning == "" || len(out.Result.Dropped) != 1 {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
}

func TestCreateNoEpicDraftRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "POST", "/api/drafts", `{"ProjectKey":"PAY","Summary":"x"}`)
	var c struct{ ID int64 }
	if resp.StatusCode != 201 || json.Unmarshal([]byte(body), &c) != nil {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	_, body = e.do(t, "GET", "/api/drafts/"+itoa(c.ID), "")
	var d struct{ EpicKey, ProjectKey string }
	if err := json.Unmarshal([]byte(body), &d); err != nil || d.EpicKey != "" || d.ProjectKey != "PAY" {
		t.Fatalf("draft: %s", body)
	}
}

func TestNoEpicWritesRejectCrossOrigin(t *testing.T) {
	e := setup(t)
	e.open(t)
	for _, r := range [][2]string{
		{"POST", "/api/noepic/attach"},
		{"POST", "/api/noepic/epic-text"},
		{"POST", "/api/suggest"},
		{"POST", "/api/suggest/cancel"},
		{"DELETE", "/api/suggestions/1"},
	} {
		if resp, _ := e.do(t, r[0], r[1], "{}", header("Origin", "http://evil.com")); resp.StatusCode != 403 {
			t.Errorf("%s %s cross-origin: %d", r[0], r[1], resp.StatusCode)
		}
		if resp, _ := e.do(t, r[0], r[1], "{}", withoutCookie); resp.StatusCode != 401 {
			t.Errorf("%s %s no cookie: %d", r[0], r[1], resp.StatusCode)
		}
	}
}

func TestEmptyKeyListsRejected(t *testing.T) {
	e := setup(t)
	e.open(t)
	for _, p := range []string{"/api/assess", "/api/suggest", "/api/noepic/epic-text"} {
		if resp, body := e.do(t, "POST", p, `{"keys":[]}`); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s", p, resp.StatusCode, body)
		}
	}
	if st := e.svc.AssessStatus(); st.Running || len(st.Epics) != 0 {
		t.Errorf("assessment started: %+v", st)
	}
}

func TestAttentionRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	resp, body := e.do(t, "GET", "/api/attention", "")
	var out struct {
		Rows []struct {
			Row struct {
				Issue struct{ Key string }
				Stuck bool
			}
			EpicKey, EpicSummary string
		}
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("attention: %d %s", resp.StatusCode, body)
	}
	// The seeded fake has PAY-5 blocked (and stuck), then PAY-8 and PAY-11 stuck (numeric key order).
	if len(out.Rows) < 3 || out.Rows[0].Row.Issue.Key != "PAY-5" || out.Rows[0].EpicKey != "PAY-1" ||
		out.Rows[1].Row.Issue.Key != "PAY-8" || out.Rows[1].EpicKey != "PAY-1" || out.Rows[2].Row.Issue.Key != "PAY-11" || out.Rows[2].EpicKey != "PAY-2" {
		t.Fatalf("rows: %s", body)
	}
}

func TestLoadingReportsBoardLoadInProgress(t *testing.T) {
	e := setup(t)
	get := func() string {
		t.Helper()
		resp, body := e.do(t, "GET", "/api/loading", "")
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, body)
		}
		return strings.TrimSpace(body)
	}
	if got := get(); got != `{"loading":false}` {
		t.Fatalf("idle: %s", got)
	}
	done := e.svc.Busy()
	if got := get(); got != `{"loading":true}` {
		t.Fatalf("busy: %s", got)
	}
	done()
	if got := get(); got != `{"loading":false}` {
		t.Fatalf("after done: %s", got)
	}
}

func TestTicketRowsCarryHasEdit(t *testing.T) {
	e := setup(t)
	e.open(t)
	if resp, body := e.do(t, "POST", "/api/edits/PAY-12", `{"description_md":"One"}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	resp, body := e.do(t, "GET", "/api/epics/PAY-3/tickets", "")
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var v []struct {
		Rows []struct {
			Issue   struct{ Key string }
			HasEdit bool
		}
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, g := range v {
		for _, r := range g.Rows {
			seen++
			if r.HasEdit != (r.Issue.Key == "PAY-12") {
				t.Errorf("%s HasEdit=%v", r.Issue.Key, r.HasEdit)
			}
		}
	}
	if seen == 0 {
		t.Fatalf("no rows: %s", body)
	}
	if resp, body := e.do(t, "POST", "/api/edits/PAY-12", `{"description_md":"Two"}`); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestTicketKeyRouteRejectsBadKey(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/api/tickets/..%2Fx", "/api/tickets/abc"} {
		if resp, _ := e.do(t, "GET", p, ""); resp.StatusCode != 400 {
			t.Errorf("%s = %d, want 400", p, resp.StatusCode)
		}
	}
}

func TestOrphansTicketsRoute(t *testing.T) {
	e := setup(t)
	e.open(t)
	for _, p := range []string{"/api/epics/_orphans/tickets", "/api/epics/_orphans/stats"} {
		resp, body := e.do(t, "GET", p, "")
		if resp.StatusCode != 200 {
			t.Errorf("%s: %d %s", p, resp.StatusCode, body)
		}
	}
	if resp, body := e.do(t, "POST", "/api/epics/_orphans/standup", ""); resp.StatusCode != 400 {
		t.Errorf("standup: %d %s", resp.StatusCode, body)
	}
}
