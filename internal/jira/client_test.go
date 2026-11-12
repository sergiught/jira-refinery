package jira

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
)

const (
	testEmail = "me@example.com"
	testToken = "s3cret"
)

func setup(t *testing.T) (*Client, *jiratest.Fake, *[]time.Duration) {
	t.Helper()
	fake, srv := jiratest.NewServer(t)
	c := New(srv.URL, testEmail, testToken, srv.Client())
	var sleeps []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }
	return c, fake, &sleeps
}

func seeded(t *testing.T) (*Client, *jiratest.Fake) {
	t.Helper()
	c, fake, _ := setup(t)
	fake.Seed()
	sf, err := c.ResolveSizeField(context.Background(), "T-Shirt Size")
	if err != nil {
		t.Fatal(err)
	}
	c.SetSizeField(sf)
	return c, fake
}

func countReqs(f *jiratest.Fake, method, path string) int {
	n := 0
	for _, r := range f.Requests() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

func TestBasicAuthHeader(t *testing.T) {
	c, fake, _ := setup(t)
	if err := c.Myself(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := fake.Requests()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(testEmail+":"+testToken))
	if len(reqs) != 1 || reqs[0].Auth != want {
		t.Fatalf("requests = %+v, want auth %q", reqs, want)
	}
}

func TestUnauthorized(t *testing.T) {
	c, fake, _ := setup(t)
	fake.FailAll(401)
	if err := c.Myself(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
}

func TestRetryOn429(t *testing.T) {
	c, fake, sleeps := setup(t)
	fake.FailNext(2, 429, 2)
	if err := c.Myself(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := *sleeps; len(got) != 2 || got[0] != 2*time.Second || got[1] != 2*time.Second {
		t.Fatalf("sleeps = %v, want [2s 2s]", got)
	}
}

func TestRetryGivesUpAfterThreeAttempts(t *testing.T) {
	c, fake, sleeps := setup(t)
	fake.FailNext(5, 429, 0)
	err := c.Myself(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 429 {
		t.Fatalf("err = %v, want APIError 429", err)
	}
	if len(*sleeps) != 2 || (*sleeps)[0] != time.Second {
		t.Fatalf("sleeps = %v, want two 1s sleeps", *sleeps)
	}
}

func TestSearchPaginates(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() {
		for i := range 250 {
			key := fmt.Sprintf("PAY-%d", 1000+i)
			fake.Issues[key] = &jiratest.FakeIssue{
				Key: key, Summary: key, IssueType: "Story", Status: "To Do",
				StatusCategory: "new", ParentKey: "PAY-9", ProjectKey: "PAY", Rank: 1000 + i,
			}
		}
	})
	fake.ResetRequests()
	// PAY-9 also has no seeded children, so exactly the 250 are returned.
	got, err := c.Children(context.Background(), []string{"PAY-9"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 250 {
		t.Fatalf("len = %d, want 250", len(got))
	}
	if n := countReqs(fake, "POST", "/rest/api/3/search/jql"); n != 3 {
		t.Fatalf("search requests = %d, want 3", n)
	}
}

func TestBoardsAndProjects(t *testing.T) {
	c, _ := seeded(t)
	boards, err := c.Boards(context.Background())
	if err != nil || len(boards) != 1 || boards[0] != (Board{ID: 1, Name: "PAY board", Type: "kanban"}) {
		t.Fatalf("boards = %+v, err %v", boards, err)
	}
	keys, err := c.BoardProjects(context.Background(), 1)
	if err != nil || len(keys) != 1 || keys[0] != "PAY" {
		t.Fatalf("projects = %v, err %v", keys, err)
	}
}

func TestResolveSizeFieldByName(t *testing.T) {
	c, _, _ := setup(t)
	sf, err := c.ResolveSizeField(context.Background(), "T-Shirt Size")
	if err != nil || sf != (SizeField{ID: "customfield_10050", Name: "T-Shirt Size", Kind: "select"}) {
		t.Fatalf("sf = %+v, err %v", sf, err)
	}
}

func TestResolveSizeFieldByID(t *testing.T) {
	c, _, _ := setup(t)
	sf, err := c.ResolveSizeField(context.Background(), "customfield_10050")
	if err != nil || sf.Name != "T-Shirt Size" {
		t.Fatalf("sf = %+v, err %v", sf, err)
	}
}

func TestResolveSizeFieldAmbiguous(t *testing.T) {
	c, fake, _ := setup(t)
	fake.Mutate(func() {
		fake.ExtraFields = append(fake.ExtraFields, jiratest.FakeField{ID: "customfield_10099", Name: "T-Shirt Size", SchemaType: "string"})
	})
	_, err := c.ResolveSizeField(context.Background(), "T-Shirt Size")
	if err == nil || !strings.Contains(err.Error(), "customfield_10050") || !strings.Contains(err.Error(), "customfield_10099") {
		t.Fatalf("err = %v, want both IDs", err)
	}
}

func TestResolveSizeFieldNotFound(t *testing.T) {
	c, _, _ := setup(t)
	if _, err := c.ResolveSizeField(context.Background(), "Nope"); err == nil {
		t.Fatal("want error")
	}
}

func TestEpicsExcludesDone(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() {
		fake.Issues["PAY-99"] = &jiratest.FakeIssue{
			Key: "PAY-99", Summary: "Old", IssueType: "Epic", Status: "Done",
			StatusCategory: "done", ProjectKey: "PAY", Updated: time.Now(),
		}
	})
	got, err := c.Epics(context.Background(), []string{"PAY"})
	if err != nil || len(got) != 3 {
		t.Fatalf("epics = %d, err %v", len(got), err)
	}
	for _, e := range got {
		if e.Key == "PAY-99" || e.IssueType != "Epic" {
			t.Fatalf("unexpected epic %+v", e)
		}
	}
}

func TestEpicsEmpty(t *testing.T) {
	c, fake := seeded(t)
	fake.ResetRequests()
	got, err := c.Epics(context.Background(), nil)
	if err != nil || len(got) != 0 || len(fake.Requests()) != 0 {
		t.Fatalf("got %v err %v reqs %d", got, err, len(fake.Requests()))
	}
}

func TestChildrenParsesFields(t *testing.T) {
	c, _ := seeded(t)
	got, err := c.Children(context.Background(), []string{"PAY-1"})
	if err != nil {
		t.Fatal(err)
	}
	var is *Issue
	for i := range got {
		if got[i].Key == "PAY-4" {
			is = &got[i]
		}
	}
	if is == nil {
		t.Fatalf("PAY-4 missing in %d children", len(got))
	}
	if is.Summary != "Support 3DS2 challenge flow" || is.Priority != "High" || is.Size != "L" ||
		is.ParentKey != "PAY-1" || is.ProjectKey != "PAY" || is.Assignee != "Alice Tran" ||
		is.IssueType != "Story" || is.Status != "To Do" || is.StatusCategory != "new" {
		t.Fatalf("fields wrong: %+v", is)
	}
	if is.Updated.IsZero() || is.DescriptionADF == nil || !strings.Contains(string(is.DescriptionADF), "Acceptance criteria") {
		t.Fatalf("updated/description wrong: %v %s", is.Updated, is.DescriptionADF)
	}
	for _, x := range got {
		if x.Key == "PAY-8" && (x.DescriptionADF != nil || x.Size != "" || x.Assignee != "") {
			t.Fatalf("PAY-8 should have empty description/size/assignee: %+v", x)
		}
	}
}

func childSize(t *testing.T, kind, value string) string {
	t.Helper()
	c, fake, _ := setup(t)
	fake.Seed()
	fake.Mutate(func() {
		fake.SizeField.Kind = kind
		fake.Issues["PAY-4"].Size = value
	})
	sf, err := c.ResolveSizeField(context.Background(), "T-Shirt Size")
	if err != nil || sf.Kind != kind {
		t.Fatalf("sf = %+v, err %v", sf, err)
	}
	c.SetSizeField(sf)
	got, err := c.Children(context.Background(), []string{"PAY-1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, is := range got {
		if is.Key == "PAY-4" {
			return is.Size
		}
	}
	t.Fatal("PAY-4 missing")
	return ""
}

func TestChildrenSizeText(t *testing.T) {
	if got := childSize(t, "text", "M"); got != "M" {
		t.Fatalf("size = %q", got)
	}
}

func TestChildrenSizeNumber(t *testing.T) {
	if got := childSize(t, "number", "3"); got != "3" {
		t.Fatalf("size = %q", got)
	}
}

func TestChildrenExcludesSubtasks(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() {
		fake.Issues["PAY-50"] = &jiratest.FakeIssue{Key: "PAY-50", IssueType: "Subtask", ParentKey: "PAY-1", ProjectKey: "PAY"}
	})
	got, err := c.Children(context.Background(), []string{"PAY-1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, is := range got {
		if is.Key == "PAY-50" {
			t.Fatal("subtask returned")
		}
	}
}

func TestCreateMetaOrder(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() {
		fake.Sizes = []string{"S", "M", "L"}
		fake.Priorities = []string{"High", "Low"}
		fake.MetaPageSize = 1
	}) // 1 per page: types and fields both paginate
	meta, err := c.CreateMeta(context.Background(), "PAY")
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.IssueTypes) != 4 { // Subtask excluded, 5 types paginated over 3 pages
		t.Fatalf("issue types = %+v", meta.IssueTypes)
	}
	for _, it := range meta.IssueTypes {
		if it.Name == "Subtask" {
			t.Fatal("subtask not excluded")
		}
		if strings.Join(it.Sizes, ",") != "S,M,L" || strings.Join(it.Priorities, ",") != "High,Low" {
			t.Fatalf("%s: sizes %v priorities %v", it.Name, it.Sizes, it.Priorities)
		}
	}
}

func stubClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL, testEmail, testToken, srv.Client())
}

func TestSearchMalformedFieldsError(t *testing.T) {
	for name, fields := range map[string]string{
		"bad updated":     `{"summary":"x","updated":"yesterday"}`,
		"numeric summary": `{"summary":42}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := stubClient(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprintf(w, `{"issues":[{"key":"PAY-1","fields":%s}],"isLast":true}`, fields)
			})
			if _, err := c.Search(context.Background(), "x"); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestCreateMetaValuesKeyVariant(t *testing.T) {
	c := stubClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issuetypes") {
			_, _ = fmt.Fprint(w, `{"values":[{"id":"1","name":"Story","subtask":false},{"id":"2","name":"Sub","subtask":true}],"startAt":0,"total":2,"isLast":true}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"values":[{"fieldId":"priority","allowedValues":[{"name":"High"}]},{"fieldId":"customfield_10050","allowedValues":[{"value":"M"}]}],"startAt":0,"total":2}`)
	})
	c.SetSizeField(SizeField{ID: "customfield_10050", Kind: "select"})
	meta, err := c.CreateMeta(context.Background(), "PAY")
	if err != nil || len(meta.IssueTypes) != 1 {
		t.Fatalf("meta = %+v, err %v", meta, err)
	}
	it := meta.IssueTypes[0]
	if it.Name != "Story" || len(it.Sizes) != 1 || it.Sizes[0] != "M" || len(it.Priorities) != 1 || it.Priorities[0] != "High" {
		t.Fatalf("it = %+v", it)
	}
}

func TestRetrySleepHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepCtx(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestNo503RetryForCreateAndUpdate(t *testing.T) {
	c, fake := seeded(t)
	title := "x"
	f := IssueFields{ProjectKey: &title, IssueTypeID: &title, Summary: &title}
	fake.FailNext(1, 503, 0)
	if _, err := c.CreateIssue(context.Background(), f); err == nil {
		t.Fatal("create: want error")
	}
	if n := countReqs(fake, "POST", "/rest/api/3/issue"); n != 1 {
		t.Fatalf("create attempts = %d, want 1", n)
	}
	fake.FailNext(1, 503, 0)
	if err := c.UpdateIssue(context.Background(), "PAY-12", IssueFields{Summary: &title}); err == nil {
		t.Fatal("update: want error")
	}
	if n := countReqs(fake, "PUT", "/rest/api/3/issue/PAY-12"); n != 1 {
		t.Fatalf("update attempts = %d, want 1", n)
	}
	fake.FailNext(1, 429, 0)
	if err := c.UpdateIssue(context.Background(), "PAY-12", IssueFields{Summary: &title}); err != nil {
		t.Fatalf("429 should still retry: %v", err)
	}
}

func TestSanitizerOpensLinksInNewTab(t *testing.T) {
	out := sanitizer.Sanitize(`<a href="https://x">l</a>`)
	if !strings.Contains(out, `target="_blank"`) || !strings.Contains(out, "noreferrer") {
		t.Fatalf("out = %s", out)
	}
}

func TestSizeFieldCandidates(t *testing.T) {
	c, fake, _ := setup(t)
	fake.Mutate(func() {
		fake.ExtraFields = append(fake.ExtraFields,
			jiratest.FakeField{ID: "customfield_10060", Name: "Zeta", SchemaType: "string"},
			jiratest.FakeField{ID: "customfield_10061", Name: "Story Points", SchemaType: "number"},
			jiratest.FakeField{ID: "customfield_10062", Name: "Alpha", SchemaType: "number"},
			jiratest.FakeField{ID: "summary", Name: "Size summary", SchemaType: "string"},
		)
	})
	got, err := c.SizeFieldCandidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range got {
		names = append(names, f.Name)
	}
	want := "Story Points,T-Shirt Size,Alpha,Zeta"
	if strings.Join(names, ",") != want {
		t.Fatalf("names = %v, want %s", names, want)
	}
	if got[0].Kind != "number" || got[1].Kind != "select" {
		t.Errorf("kinds = %+v", got)
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	var hit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()
	if err := New(srv.URL, testEmail, testToken, nil).Myself(context.Background()); err == nil {
		t.Error("want error for 302")
	} else if !strings.Contains(err.Error(), target.URL) {
		t.Errorf("error %q does not contain Location %q", err, target.URL)
	}
	if hit.Load() {
		t.Error("redirect target was fetched")
	}
}

func TestBoardFilterRejectsZero(t *testing.T) {
	for _, id := range []string{"0", "-3"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/rest/agile/1.0/board/1/configuration" {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, `{"filter":{"id":%q}}`, id)
		}))
		got, err := New(srv.URL, testEmail, testToken, nil).BoardFilter(context.Background(), 1)
		srv.Close()
		if err == nil {
			t.Errorf("filter id %q: got %d, want error", id, got)
		}
	}
}

func TestSearchNStopsAtLimit(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() {
		for i := range 250 {
			key := fmt.Sprintf("PAY-%d", 1000+i)
			fake.Issues[key] = &jiratest.FakeIssue{Key: key, Summary: key, IssueType: "Story", Status: "To Do", StatusCategory: "new", ParentKey: "PAY-9", ProjectKey: "PAY", Rank: 1000 + i}
		}
	})
	fake.ResetRequests()
	jql := "parent in (PAY-9) AND issuetype not in subTaskIssueTypes() AND statusCategory != Done ORDER BY rank"
	got, truncated, err := c.SearchN(context.Background(), jql, 150)
	if err != nil || len(got) != 150 || !truncated {
		t.Fatalf("len = %d, truncated = %v, err = %v; want 150, true, nil", len(got), truncated, err)
	}
	if n := countReqs(fake, "POST", "/rest/api/3/search/jql"); n != 2 {
		t.Fatalf("search requests = %d, want 2", n)
	}
	fake.ResetRequests()
	got, truncated, err = c.SearchN(context.Background(), jql, 0)
	if err != nil || len(got) != 250 || truncated {
		t.Fatalf("unbounded: len = %d, truncated = %v, err = %v", len(got), truncated, err)
	}
	if n := countReqs(fake, "POST", "/rest/api/3/search/jql"); n != 3 {
		t.Fatalf("unbounded search requests = %d, want 3", n)
	}
	// A limit that lands exactly on the last page is not truncated.
	got, truncated, err = c.SearchN(context.Background(), jql, 250)
	if err != nil || len(got) != 250 || truncated {
		t.Fatalf("exact: len = %d, truncated = %v, err = %v", len(got), truncated, err)
	}
}

func TestBoardFilter(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() { fake.Boards[0].FilterID = 10001 })
	id, err := c.BoardFilter(context.Background(), 1)
	if err != nil || id != 10001 {
		t.Fatalf("filter = %d, err %v", id, err)
	}
	fake.Mutate(func() { fake.Boards[0].FilterID = 0 })
	if _, err := c.BoardFilter(context.Background(), 1); err == nil {
		t.Fatal("no filter: want error")
	}
	var apiErr *APIError
	if _, err := c.BoardFilter(context.Background(), 404); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Fatalf("unknown board: err = %v, want *APIError 404", err)
	}
}

func TestNoEpicFilterScope(t *testing.T) {
	c, fake := seeded(t)
	fake.Mutate(func() { fake.Boards[0].FilterID = 10001 })
	byFilter, truncated, err := c.NoEpic(context.Background(), "filter = 10001", NoEpicLimit)
	if err != nil || truncated {
		t.Fatalf("filter scope: truncated %v, err %v", truncated, err)
	}
	byProject, _, err := c.NoEpic(context.Background(), "project in (PAY)", NoEpicLimit)
	if err != nil || len(byProject) != len(byFilter) || len(byFilter) == 0 {
		t.Fatalf("project scope: %d vs filter scope %d, err %v", len(byProject), len(byFilter), err)
	}
	var apiErr *APIError
	if _, _, err := c.NoEpic(context.Background(), "filter = 0", NoEpicLimit); !errors.As(err, &apiErr) || apiErr.Status != 400 {
		t.Fatalf("filter = 0: err = %v, want *APIError 400", err)
	}
	if _, _, err := c.NoEpic(context.Background(), "filter = 99999", NoEpicLimit); !errors.As(err, &apiErr) || apiErr.Status != 400 {
		t.Fatalf("unknown filter: err = %v, want *APIError 400", err)
	}
	got, truncated, err := c.NoEpic(context.Background(), "project in (PAY)", 2)
	if err != nil || len(got) != 2 || !truncated {
		t.Fatalf("limit 2: len %d truncated %v err %v", len(got), truncated, err)
	}
	if is, truncated, err := c.NoEpic(context.Background(), "", NoEpicLimit); is != nil || truncated || err != nil {
		t.Fatalf("empty scope: %v %v %v", is, truncated, err)
	}
}

func TestDoneChildrenReturnsOnlyDone(t *testing.T) {
	c, fake := seeded(t)
	got, err := c.DoneChildren(context.Background(), []string{"PAY-1", "PAY-3"})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, is := range got {
		keys = append(keys, is.Key)
		if is.StatusCategory != "done" {
			t.Errorf("%s status category = %q, want done", is.Key, is.StatusCategory)
		}
	}
	if want := []string{"PAY-6", "PAY-13"}; !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	found := false
	for _, r := range fake.Requests() {
		if strings.Contains(string(r.Body), "AND statusCategory = Done ORDER BY rank") {
			found = true
		}
	}
	if !found {
		t.Error("no search carried the statusCategory = Done clause")
	}
}

func TestChildrenExcludesDone(t *testing.T) {
	c, fake := seeded(t)
	got, err := c.Children(context.Background(), []string{"PAY-1"})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, is := range got {
		keys = append(keys, is.Key)
	}
	if slices.Contains(keys, "PAY-6") || !slices.Contains(keys, "PAY-4") {
		t.Errorf("keys = %v", keys)
	}
	found := false
	for _, r := range fake.Requests() {
		if strings.Contains(string(r.Body), "AND statusCategory != Done ORDER BY rank") {
			found = true
		}
	}
	if !found {
		t.Error("no search carried the statusCategory != Done clause")
	}
}
