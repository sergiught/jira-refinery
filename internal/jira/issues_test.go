package jira

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
)

func TestIssueDetail(t *testing.T) {
	c, _ := seeded(t)
	d, err := c.Issue(context.Background(), "PAY-4")
	if err != nil {
		t.Fatal(err)
	}
	if d.Key != "PAY-4" || d.Summary == "" || d.Size != "L" {
		t.Fatalf("base fields: %+v", d.Issue)
	}
	if len(d.Comments) != 1 || d.Comments[0].Author != "Alice Tran" || d.Comments[0].Created.IsZero() || !strings.Contains(d.Comments[0].HTML, "design review") {
		t.Fatalf("comments = %+v", d.Comments)
	}
	if len(d.Links) != 1 || d.Links[0].Direction != "outward" || d.Links[0].Type != "Blocks" || d.Links[0].Key != "PAY-5" || d.Links[0].Summary == "" {
		t.Fatalf("links = %+v", d.Links)
	}
	if len(d.Subtasks) != 1 || d.Subtasks[0].Key != "PAY-16" {
		t.Fatalf("subtasks = %+v", d.Subtasks)
	}
	if !strings.HasSuffix(d.BrowseURL, "/browse/PAY-4") || !strings.HasPrefix(d.BrowseURL, c.baseURL) {
		t.Fatalf("BrowseURL = %q", d.BrowseURL)
	}
	if !strings.Contains(d.DescriptionHTML, "<p>") {
		t.Fatalf("description html = %q", d.DescriptionHTML)
	}
	d5, err := c.Issue(context.Background(), "PAY-5")
	if err != nil || len(d5.Links) != 1 || d5.Links[0].Direction != "inward" || d5.Links[0].Key != "PAY-4" {
		t.Fatalf("inward link: %+v %v", d5.Links, err)
	}
}

func TestIssueDetailSanitizes(t *testing.T) {
	c, _ := seeded(t)
	d, err := c.Issue(context.Background(), "PAY-14")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(d.DescriptionHTML, "<script") || !strings.Contains(d.DescriptionHTML, "<table") {
		t.Fatalf("description = %q", d.DescriptionHTML)
	}
	if len(d.Comments) != 1 || strings.Contains(d.Comments[0].HTML, "onerror") {
		t.Fatalf("comments = %+v", d.Comments)
	}
}

func TestIssueNotFound(t *testing.T) {
	c, _ := seeded(t)
	_, err := c.Issue(context.Background(), "PAY-999")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("err = %v", err)
	}
}

func sp(s string) *string { return &s }

func TestCreateIssuePayload(t *testing.T) {
	c, fake := seeded(t)
	key, err := c.CreateIssue(context.Background(), IssueFields{
		ProjectKey: sp("PAY"), IssueTypeID: sp("10001"), ParentKey: sp("PAY-12"),
		Summary: sp("New thing"), Priority: sp("High"), Size: sp("M"),
		DescriptionADF: json.RawMessage(`{"type":"doc","version":1,"content":[]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Fields map[string]json.RawMessage `json:"fields"`
	}
	var found bool
	for _, r := range fake.Requests() {
		if r.Method == "POST" && r.Path == "/rest/api/3/issue" {
			found = true
			if err := json.Unmarshal(r.Body, &body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found {
		t.Fatal("no create request")
	}
	var parent struct{ Key string }
	var size struct{ Value string }
	var prio struct{ Name string }
	var it struct{ ID string }
	var proj struct{ Key string }
	for k, v := range map[string]any{"parent": &parent, "customfield_10050": &size, "priority": &prio, "issuetype": &it, "project": &proj} {
		if err := json.Unmarshal(body.Fields[k], v); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	if parent.Key != "PAY-12" || size.Value != "M" || prio.Name != "High" || it.ID != "10001" || proj.Key != "PAY" {
		t.Fatalf("body = %s", body.Fields)
	}
	kids, err := c.Children(context.Background(), []string{"PAY-12"})
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	for _, k := range kids {
		ok = ok || k.Key == key
	}
	if !ok {
		t.Fatalf("created %s not in children %v", key, kids)
	}
	d, err := c.Issue(context.Background(), key)
	if err != nil || d.Summary != "New thing" || d.Size != "M" {
		t.Fatalf("fetch created: %+v %v", d.Issue, err)
	}
}

func TestUpdateOnlySetFields(t *testing.T) {
	c, fake := seeded(t)
	if err := c.UpdateIssue(context.Background(), "PAY-4", IssueFields{Summary: sp("Renamed")}); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Fields map[string]json.RawMessage `json:"fields"`
	}
	for _, r := range fake.Requests() {
		if r.Method == "PUT" {
			if err := json.Unmarshal(r.Body, &body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(body.Fields) != 1 || string(body.Fields["summary"]) != `"Renamed"` {
		t.Fatalf("fields = %v", body.Fields)
	}
	d, _ := c.Issue(context.Background(), "PAY-4")
	if d.Summary != "Renamed" {
		t.Fatalf("summary = %q", d.Summary)
	}
	err := c.UpdateIssue(context.Background(), "PAY-999", IssueFields{Summary: sp("x")})
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("err = %v", err)
	}
}

func TestSizeWriteShapes(t *testing.T) {
	c := New("http://x", "a", "b", nil)
	for kind, want := range map[string]string{"select": `{"value":"3"}`, "text": `"3"`, "number": `3`} {
		c.SetSizeField(SizeField{ID: "cf", Kind: kind})
		m, err := c.fieldsPayload(IssueFields{Size: sp("3")})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(m["cf"])
		if string(b) != want {
			t.Errorf("%s: %s want %s", kind, b, want)
		}
	}
	c.SetSizeField(SizeField{ID: "cf", Kind: "number"})
	if _, err := c.fieldsPayload(IssueFields{Size: sp("abc")}); err == nil {
		t.Error("want error for non-numeric size")
	}
}

func TestIssueDescriptionFromADF(t *testing.T) {
	c, _ := seeded(t)
	d, err := c.Issue(context.Background(), "PAY-15")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`<div class="panel panel--info">`, `panel--success`, `panel--note`, "<code>GET /api/payouts/{id}/summary</code>"} {
		if !strings.Contains(d.DescriptionHTML, w) {
			t.Errorf("missing %q in %s", w, d.DescriptionHTML)
		}
	}
	if strings.Contains(d.DescriptionHTML, "Unknown macro") {
		t.Errorf("used JIRA's broken rendering: %s", d.DescriptionHTML)
	}
}

func TestIssueFallsBackToRenderedHTML(t *testing.T) {
	c, f := seeded(t)
	f.Lock()
	f.Issues["PAY-13"].Description = json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"x"}}]}]}`)
	f.Issues["PAY-13"].RenderedHTML = `<p class="x" onclick="1">rendered by jira</p>`
	f.Issues["PAY-13"].Comments = []jiratest.FakeComment{{Author: "A", HTML: "<p>html comment</p>"}}
	f.Unlock()
	d, err := c.Issue(context.Background(), "PAY-13")
	if err != nil {
		t.Fatal(err)
	}
	if d.DescriptionHTML != "<p>rendered by jira</p>" {
		t.Fatalf("description = %q", d.DescriptionHTML)
	}
	if len(d.Comments) != 1 || d.Comments[0].HTML != "<p>html comment</p>" {
		t.Fatalf("comments = %+v", d.Comments)
	}
}

func TestCommentFromADFAndClassPolicy(t *testing.T) {
	c, f := seeded(t)
	f.Lock()
	f.Issues["PAY-13"].Comments = []jiratest.FakeComment{{
		Author: "A", HTML: "<p>fallback</p>",
		Body: json.RawMessage(`{"type":"doc","content":[{"type":"panel","attrs":{"panelType":"tip"},"content":[{"type":"paragraph","content":[{"type":"text","text":"x{id}","marks":[{"type":"code"}]}]}]}]}`),
	}}
	f.Unlock()
	d, err := c.Issue(context.Background(), "PAY-13")
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Comments[0].HTML; got != `<div class="panel panel--tip"><p><code>x{id}</code></p></div>` {
		t.Fatalf("comment = %q", got)
	}
	if got := sanitizer.Sanitize(`<div class="evil panel--info">a</div><span class="mention">m</span><span class="x">s</span><code class="language-go">c</code><code class="bad cls">d</code>`); got != `<div>a</div><span class="mention">m</span><span>s</span><code class="language-go">c</code><code>d</code>` {
		t.Fatalf("sanitised = %q", got)
	}
}

func TestSearchParsesIDCreatedBlockedBy(t *testing.T) {
	c, fake := seeded(t)
	created := time.Date(2026, 9, 3, 10, 30, 0, 0, time.UTC)
	fake.Mutate(func() {
		fake.Issues["PAY-8"].ID = "10042"
		fake.Issues["PAY-8"].Created = created
		fake.Issues["PAY-8"].Links = []jiratest.FakeLink{
			{Type: "Blocks", Direction: "inward", Key: "PAY-4"},
			{Type: "Blocks", Direction: "inward", Key: "PAY-6"},
			{Type: "Blocks", Direction: "outward", Key: "PAY-7"},
		}
		fake.Issues["PAY-6"].Status, fake.Issues["PAY-6"].StatusCategory = "Done", "done"
	})
	kids, err := c.Children(context.Background(), []string{"PAY-1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kids {
		if k.Key != "PAY-8" {
			continue
		}
		if k.ID != "10042" || !k.Created.Equal(created) || len(k.BlockedBy) != 1 || k.BlockedBy[0] != "PAY-4" {
			t.Fatalf("PAY-8 = %+v", k)
		}
		return
	}
	t.Fatal("PAY-8 not found")
}

func TestNoEpicListsOpenParentlessNonEpics(t *testing.T) {
	c, _ := seeded(t)
	got, _, err := c.NoEpic(context.Background(), "project in (PAY)", NoEpicLimit)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	var labelled bool
	for _, is := range got {
		keys = append(keys, is.Key)
		if reflect.DeepEqual(is.Labels, []string{"auth", "security"}) {
			labelled = true
		}
	}
	want := []string{"PAY-22", "PAY-21", "PAY-20", "PAY-19", "PAY-18", "PAY-17"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if !labelled {
		t.Fatalf("no issue has labels [auth security]: %+v", got)
	}
}

func TestNoEpicEmptyProjects(t *testing.T) {
	c, fake := seeded(t)
	fake.ResetRequests()
	got, _, err := c.NoEpic(context.Background(), "", NoEpicLimit)
	if err != nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("%d requests made", n)
	}
}

func TestSetParentSendsParentOnly(t *testing.T) {
	var method, path string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := New(srv.URL, testEmail, testToken, srv.Client())
	if err := c.SetParent(context.Background(), "PAY-17", "PAY-1"); err != nil {
		t.Fatal(err)
	}
	if method != "PUT" || path != "/rest/api/3/issue/PAY-17" {
		t.Fatalf("%s %s", method, path)
	}
	if string(body) != `{"fields":{"parent":{"key":"PAY-1"}}}` {
		t.Fatalf("body = %s", body)
	}
}

func TestSetParentOnFakeMovesIssue(t *testing.T) {
	c, _ := seeded(t)
	ctx := context.Background()
	if err := c.SetParent(ctx, "PAY-17", "PAY-1"); err != nil {
		t.Fatal(err)
	}
	has := func(list []Issue, key string) bool {
		for _, is := range list {
			if is.Key == key {
				return true
			}
		}
		return false
	}
	kids, err := c.Children(ctx, []string{"PAY-1"})
	if err != nil || !has(kids, "PAY-17") {
		t.Fatalf("children = %+v, %v", kids, err)
	}
	ne, _, err := c.NoEpic(ctx, "project in (PAY)", NoEpicLimit)
	if err != nil || has(ne, "PAY-17") {
		t.Fatalf("noepic = %+v, %v", ne, err)
	}
}
