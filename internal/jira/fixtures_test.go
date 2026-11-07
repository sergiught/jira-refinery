package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sergiught/jira-refinery/internal/adf"
)

func fixtureClient(t *testing.T, routes map[string]string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(body, ".json") {
			b, err := os.ReadFile(filepath.Join("testdata", body))
			if err != nil {
				t.Error(err)
			}
			_, _ = w.Write(b)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "me@example.com", "tok", srv.Client())
	c.SetSizeField(SizeField{ID: "customfield_10044", Name: "T-Shirt Size", Kind: "select"})
	return c
}

func TestRealSearchFixture(t *testing.T) {
	c := fixtureClient(t, map[string]string{"POST /rest/api/3/search/jql": "search.json"})
	got, err := c.Children(context.Background(), []string{"TLC-1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ key, summary, status, typ, prio, size string }{
		{"TLC-3", "Show batch number in assessment progress", "To Do", "Story", "High", "S"},
		{"TLC-4", "Use verdict threshold table in assess prompt", "To Do", "Story", "Medium", "M"},
		{"TLC-5", "assessment is slow", "To Do", "Task", "Low", ""},
		{"TLC-6", "Re-assess only changed tickets", "To Do", "Story", "Medium", "M"},
		{"TLC-7", "Fix summary", "To Do", "Task", "Medium", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d issues", len(got))
	}
	for i, w := range want {
		g := got[i]
		if g.Key != w.key || g.Summary != w.summary || g.Status != w.status || g.IssueType != w.typ ||
			g.ParentKey != "TLC-1" || g.Priority != w.prio || g.Size != w.size {
			t.Errorf("issue %d = %+v", i, g)
		}
	}
}

func TestRealIssueTableFixture(t *testing.T) {
	c := fixtureClient(t, map[string]string{"GET /rest/api/3/issue/TLC-4": "issue_table.json"})
	d, err := c.Issue(context.Background(), "TLC-4")
	if err != nil {
		t.Fatal(err)
	}
	if d.Key != "TLC-4" || d.DescriptionHTML == "" {
		t.Fatalf("detail = %+v", d)
	}
	_, un, err := adf.ToMarkdown(d.DescriptionADF)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, u := range un {
		if u == "table" {
			found = true
		}
	}
	if !found {
		t.Fatalf("unsupported = %v, want table", un)
	}
}

func TestRealCreateMetaFixtures(t *testing.T) {
	listing := func(id string) string {
		return `{"startAt":0,"maxResults":50,"total":1,"issueTypes":[{"id":"` + id + `","name":"Story","subtask":false}]}`
	}
	c := fixtureClient(t, map[string]string{
		"GET /rest/api/3/issue/createmeta/TLC/issuetypes":       listing("10005"),
		"GET /rest/api/3/issue/createmeta/TLC/issuetypes/10005": "createmeta_company_story.json",
		"GET /rest/api/3/issue/createmeta/TLT/issuetypes":       listing("10010"),
		"GET /rest/api/3/issue/createmeta/TLT/issuetypes/10010": "createmeta_team_story.json",
	})
	m, err := c.CreateMeta(context.Background(), "TLC")
	if err != nil || len(m.IssueTypes) != 1 {
		t.Fatalf("%+v %v", m, err)
	}
	if !reflect.DeepEqual(m.IssueTypes[0].Sizes, []string{"XS", "S", "M", "L", "XL"}) || len(m.IssueTypes[0].Priorities) == 0 {
		t.Fatalf("company meta = %+v", m.IssueTypes[0])
	}
	m, err = c.CreateMeta(context.Background(), "TLT")
	if err != nil || len(m.IssueTypes) != 1 {
		t.Fatalf("%+v %v", m, err)
	}
	if len(m.IssueTypes[0].Sizes) != 0 || len(m.IssueTypes[0].Priorities) != 0 {
		t.Fatalf("team meta = %+v", m.IssueTypes[0])
	}
}
