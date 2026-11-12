package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/board"
	"github.com/sergiught/jira-refinery/internal/events"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
	"github.com/sergiught/jira-refinery/internal/store"
)

type env struct {
	svc  *Service
	fake *jiratest.Fake
	st   *store.Store
	hub  *events.Hub
	home string
}

func setup(t *testing.T) *env {
	t.Helper()
	fake, srv := jiratest.NewServer(t)
	fake.Seed()
	c := jira.New(srv.URL, "me@example.com", "tok", srv.Client())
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
	home := t.TempDir()
	return &env{New(c, st, hub, Folders{Workspace: "/tmp/workspace", Home: home}), fake, st, hub, home}
}

func (e *env) open(t *testing.T) {
	t.Helper()
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.waitDone(t)
}

// waitDone blocks until the finished-children stage of the current load has landed.
func (e *env) waitDone(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if pending, _ := e.svc.DoneStatus(); !pending {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("done stage did not finish")
}

// waitNoEpic blocks until the no-epic stage of the current load has landed.
func (e *env) waitNoEpic(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if pending, _ := e.svc.NoEpicStatus(); !pending {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no-epic stage did not finish")
}

// noEpicJQLs returns the JQL of every recorded no-epic search.
func (e *env) noEpicJQLs() []string {
	var out []string
	for _, r := range e.fake.Requests() {
		if r.Method == "POST" && r.Path == "/rest/api/3/search/jql" && bytes.Contains(r.Body, []byte("parent is EMPTY")) {
			out = append(out, string(r.Body))
		}
	}
	return out
}

func str(s string) *string { return &s }

func waitEvent(t *testing.T, ch <-chan events.Event, typ string) events.Event {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == typ {
				return ev
			}
		case <-timeout:
			t.Fatalf("no %s event", typ)
		}
	}
}

func TestOpenBoardLoadsEpicsAndRows(t *testing.T) {
	e := setup(t)
	e.open(t)
	eps, err := e.svc.Epics()
	if err != nil || len(eps) != 3 {
		t.Fatalf("epics = %d, %v", len(eps), err)
	}
	rows, err := e.svc.EpicRows("PAY-3")
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	if e.svc.CurrentBoard() != 1 {
		t.Fatal("CurrentBoard")
	}
	if v, _ := e.st.Get("last_board"); v != "1" {
		t.Fatalf("last_board = %q", v)
	}
	if e.svc.Meta().Name != "Story" {
		t.Fatalf("meta = %+v", e.svc.Meta())
	}
}

func TestTicketsEmptyEpic(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-99"] = &jiratest.FakeIssue{
			Key: "PAY-99", Summary: "Empty", IssueType: "Epic",
			Status: "To Do", StatusCategory: "new", ProjectKey: "PAY", Updated: time.Now(),
		}
	})
	e.open(t)
	g, err := e.svc.Tickets("PAY-99", "priority", false)
	if err != nil || len(g) != 0 {
		t.Fatalf("groups = %v, %v", g, err)
	}
}

func TestTicketsGroupedWithDraftRow(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "New", Priority: "High", Size: "S"})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := e.svc.Tickets("PAY-3", "priority", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.Name != "High" {
			continue
		}
		for _, r := range g.Rows {
			if r.DraftID == id && r.Issue.Summary == "New" {
				return
			}
		}
	}
	t.Fatalf("draft row not in High group: %+v", groups)
}

func TestCreateDraftRejectsBadSize(t *testing.T) {
	e := setup(t)
	e.open(t)
	_, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "x", Size: "XXXL"})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "XS, S, M, L, XL") {
		t.Fatalf("err = %v", err)
	}
}

func TestOrphanedDrafts(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.st.CreateDraft(store.Draft{EpicKey: "GONE-1", Summary: "lost", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := e.svc.Epics()
	if eps[len(eps)-1].Epic.Key != "_orphans" {
		t.Fatalf("no _orphans: %+v", eps)
	}
	_, err = e.svc.PushDraft(context.Background(), id)
	if !errors.Is(err, ErrOrphanedDraft) {
		t.Fatalf("err = %v", err)
	}
}

func TestPushDraftCreatesInJira(t *testing.T) {
	e := setup(t)
	e.open(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	id, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "Pushed", DescriptionMD: "hello", Priority: "High"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.svc.PushDraft(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Lock()
	is := e.fake.Issues[key]
	e.fake.Unlock()
	if is == nil || is.ParentKey != "PAY-3" || is.Summary != "Pushed" || is.Priority != "High" {
		t.Fatalf("issue = %+v", is)
	}
	if d, _ := e.st.Draft(id); d != nil {
		t.Fatal("draft not deleted")
	}
	ev := waitEvent(t, ch, "draft.pushed")
	if m := ev.Data.(map[string]any); m["key"] != key {
		t.Fatalf("data = %v", ev.Data)
	}
	rows, _ := e.svc.EpicRows("PAY-3")
	if len(rows) != 4 {
		t.Fatalf("rows = %d", len(rows))
	}
}

func TestProposeEditDiff(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{DescriptionMD: str("Finance reconciles by hand.\n\nBRAND NEW LINE")}, true); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.Ticket(ctx, "PAY-12")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range v.EditDiff {
		if l.Op == "+" && strings.Contains(l.Text, "BRAND NEW LINE") {
			found = true
		}
	}
	if !found || v.EditStale {
		t.Fatalf("diff = %+v stale=%v", v.EditDiff, v.EditStale)
	}
}

func TestPushEditStale(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Renamed")}, true); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() { e.fake.Issues["PAY-12"].Updated = e.fake.Issues["PAY-12"].Updated.Add(time.Hour) })
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{}); !errors.Is(err, ErrStale) {
		t.Fatalf("err = %v", err)
	}
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{AcceptStale: true}); err != nil {
		t.Fatal(err)
	}
	if ed, _ := e.st.Edit("PAY-12"); ed != nil {
		t.Fatal("edit not deleted")
	}
	if is, ok := e.svc.CachedIssue("PAY-12"); !ok || is.Summary != "Renamed" {
		t.Fatalf("cached = %+v %v", is, ok)
	}
	v, _ := e.svc.Ticket(ctx, "PAY-12")
	if v.Detail.Summary != "Renamed" {
		t.Fatalf("ticket cache stale: %q", v.Detail.Summary)
	}
}

func TestPushEditLossy(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-14", store.EditFields{DescriptionMD: str("Replaced")}, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PushEdit(ctx, "PAY-14", PushOpts{}); !errors.Is(err, ErrLossyPush) {
		t.Fatalf("err = %v", err)
	}
	if err := e.svc.PushEdit(ctx, "PAY-14", PushOpts{AcceptLoss: true}); err != nil {
		t.Fatal(err)
	}
}

func TestPushEditOnlyChangedFields(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Only summary")}, true); err != nil {
		t.Fatal(err)
	}
	e.fake.ResetRequests()
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range e.fake.Requests() {
		if r.Method != http.MethodPut {
			continue
		}
		var b struct {
			Fields map[string]json.RawMessage `json:"fields"`
		}
		if err := json.Unmarshal(r.Body, &b); err != nil {
			t.Fatal(err)
		}
		if len(b.Fields) != 1 || b.Fields["summary"] == nil {
			t.Fatalf("fields = %v", b.Fields)
		}
		return
	}
	t.Fatal("no PUT recorded")
}

func TestAuthErrorPublishesEvent(t *testing.T) {
	e := setup(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	e.fake.FailAll(401)
	if err := e.svc.OpenBoard(context.Background(), 1); !errors.Is(err, jira.ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	waitEvent(t, ch, "jira.auth_error")
}

func TestNoJiraWritesOutsidePush(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.open(t)
	if _, err := e.svc.Tickets("PAY-3", "size", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Ticket(ctx, "PAY-12"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "d"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("x")}, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DiscardEdit("PAY-12"); err != nil {
		t.Fatal(err)
	}
	if len(e.fake.Requests()) == 0 {
		t.Fatal("no requests recorded; test is vacuous")
	}
	for _, r := range e.fake.Requests() {
		if (r.Method == http.MethodPost || r.Method == http.MethodPut) && strings.HasPrefix(r.Path, "/rest/api/3/issue") {
			t.Fatalf("write: %s %s", r.Method, r.Path)
		}
	}
}

func TestPushDraftConcurrentGuard(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "Once"})
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	e.fake.Mutate(func() { e.fake.CreateGate = gate })
	e.fake.ResetRequests()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	run := func(i int) {
		defer wg.Done()
		_, errs[i] = e.svc.PushDraft(context.Background(), id)
	}
	wg.Add(1)
	go run(0)
	deadline := time.Now().Add(2 * time.Second)
	for len(e.fake.Requests()) == 0 || !hasPost(e.fake) {
		if time.Now().After(deadline) {
			t.Fatal("first create never reached JIRA")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := e.svc.PushDraft(context.Background(), id); !errors.Is(err, ErrPushInProgress) {
		t.Fatalf("second push err = %v", err)
	}
	close(gate)
	wg.Wait()
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	posts := 0
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/rest/api/3/issue" {
			posts++
		}
	}
	if posts != 1 {
		t.Fatalf("posts = %d", posts)
	}
}

func hasPost(f *jiratest.Fake) bool {
	for _, r := range f.Requests() {
		if r.Method == http.MethodPost && r.Path == "/rest/api/3/issue" {
			return true
		}
	}
	return false
}

// closingAPI closes the store right after a successful JIRA write.
type closingAPI struct {
	JiraAPI
	st *store.Store
}

func (c closingAPI) CreateIssue(ctx context.Context, f jira.IssueFields) (string, error) {
	k, err := c.JiraAPI.CreateIssue(ctx, f)
	_ = c.st.Close()
	return k, err
}

func (c closingAPI) UpdateIssue(ctx context.Context, k string, f jira.IssueFields) error {
	err := c.JiraAPI.UpdateIssue(ctx, k, f)
	_ = c.st.Close()
	return err
}

func TestPushDraftDeleteFailureStillCompletes(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, _ := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "Made"})
	e.svc.jira = closingAPI{e.svc.jira, e.st}
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	key, err := e.svc.PushDraft(context.Background(), id)
	if key == "" || err == nil {
		t.Fatalf("key=%q err=%v", key, err)
	}
	waitEvent(t, ch, "draft.pushed")
	rows := e.svc.c.children["PAY-3"]
	found := false
	for _, r := range rows {
		found = found || r.Key == key
	}
	if !found {
		t.Fatal("children not refreshed")
	}
}

func TestPushEditDeleteFailureStillCompletes(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Gone")}, true); err != nil {
		t.Fatal(err)
	}
	e.svc.jira = closingAPI{e.svc.jira, e.st}
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{}); err == nil {
		t.Fatal("want delete error")
	}
	waitEvent(t, ch, "edit.pushed")
	if is, _ := e.svc.CachedIssue("PAY-12"); is.Summary != "Gone" {
		t.Fatalf("cache = %q", is.Summary)
	}
}

func TestBlankSummaryRejected(t *testing.T) {
	e := setup(t)
	e.open(t)
	if _, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "  "}); !errors.Is(err, ErrValidation) {
		t.Fatalf("create err = %v", err)
	}
	if err := e.svc.UpdateDraft(store.Draft{EpicKey: "PAY-3", Summary: ""}); !errors.Is(err, ErrValidation) {
		t.Fatalf("update err = %v", err)
	}
	if err := e.svc.ProposeEdit(context.Background(), "PAY-12", store.EditFields{Summary: str(" ")}, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("propose err = %v", err)
	}
}

func TestProposeEditRejectsEmptyPriorityAndSize(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Priority: str("")}, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("priority err = %v", err)
	}
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Size: str("")}, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("size err = %v", err)
	}
}

func TestPushEditMentionIsLossy(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-12"].Description = json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"mention","attrs":{"id":"1","text":"@Dana"}}]}]}`)
	})
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{DescriptionMD: str("Replaced")}, true); err != nil {
		t.Fatal(err)
	}
	var lp *LossyPushError
	err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{})
	if !errors.As(err, &lp) || len(lp.Unsupported) != 1 || lp.Unsupported[0] != "mention" {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadFillsTimings(t *testing.T) {
	e := setup(t)
	e.fake.ResetRequests()
	e.open(t)
	rows, err := e.svc.EpicRows("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	var got *board.Row
	for i := range rows {
		if rows[i].Issue.Key == "PAY-5" {
			got = &rows[i]
		}
	}
	if got == nil || got.StatusSince == nil {
		t.Fatalf("PAY-5 row = %+v", got)
	}
	if want := board.WorkDays(*got.StatusSince, time.Now()); got.DaysInStatus != want || !got.Stuck {
		t.Fatalf("days = %d (want %d), stuck = %v", got.DaysInStatus, want, got.Stuck)
	}
	// Stage 1 and stage 3 each fetch history. PAY-4 is a "new" child: its id
	// (10004) must never be requested; PAY-5's must be.
	var bulks, with5 int
	for _, r := range e.fake.Requests() {
		if strings.HasSuffix(r.Path, "/changelog/bulkfetch") {
			bulks++
			if strings.Contains(string(r.Body), "10004") {
				t.Fatalf("bulk body = %s", r.Body)
			}
			if strings.Contains(string(r.Body), "10005") {
				with5++
			}
		}
	}
	if bulks == 0 || with5 != 1 {
		t.Fatalf("bulkfetch requests = %d, with PAY-5 = %d", bulks, with5)
	}
}

func TestLoadSurvivesChangelogError(t *testing.T) {
	e := setup(t)
	e.fake.FailBulkChangelog(500)
	e.open(t)
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	for _, r := range rows {
		if r.StatusSince != nil || r.Stuck {
			t.Fatalf("row %s has timing: %+v", r.Issue.Key, r)
		}
	}
}

func TestLoadChangelogUnauthorized(t *testing.T) {
	e := setup(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	e.fake.FailBulkChangelog(401)
	err := e.svc.OpenBoard(context.Background(), 1)
	if !errors.Is(err, jira.ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	waitEvent(t, ch, "jira.auth_error")
}

func TestEpicStatsService(t *testing.T) {
	e := setup(t)
	e.open(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	if n := st.Counts.New + st.Counts.InProgress + st.Counts.Done; n != len(rows)+1 || st.Counts.Done != 1 || st.Counts.InProgress == 0 {
		t.Fatalf("counts = %+v for %d rows", st.Counts, len(rows))
	}
	if _, err := e.svc.EpicStats("NOPE-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown epic err = %v", err)
	}
	if z, err := e.svc.EpicStats(OrphansKey); err != nil || z.Counts != (board.Breakdown{}) {
		t.Fatalf("orphans = %+v, %v", z, err)
	}
}

func TestTicketsGroupStatus(t *testing.T) {
	e := setup(t)
	e.open(t)
	g, err := e.svc.Tickets("PAY-1", "status", false)
	if err != nil || len(g) < 2 {
		t.Fatalf("groups = %v, %v", g, err)
	}
	if g[0].Name != "To Do" {
		t.Fatalf("first group = %q", g[0].Name)
	}
}

func TestLoadCachesNoEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	rows, err := e.svc.NoEpicRows()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PAY-22", "PAY-21", "PAY-20", "PAY-19", "PAY-18", "PAY-17"}
	if len(rows) != len(want) {
		t.Fatalf("rows = %d, want %d", len(rows), len(want))
	}
	for i, r := range rows {
		if r.DraftID != 0 || r.Issue.Key != want[i] {
			t.Errorf("row %d = %+v, want %s", i, r, want[i])
		}
		if r.Issue.Labels == nil {
			t.Errorf("row %s has no labels", r.Issue.Key)
		}
		if r.Assessment != nil {
			t.Errorf("row %s has assessment", r.Issue.Key)
		}
	}
	eps, err := e.svc.Epics()
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 3 {
		t.Errorf("epics = %d, want 3", len(eps))
	}
}

func TestNoEpicRowsDraftsFirst(t *testing.T) {
	e := setup(t)
	e.open(t)
	if _, err := e.st.CreateDraft(store.Draft{ProjectKey: "PAY", Summary: "x"}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.svc.NoEpicRows()
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].DraftID == 0 || rows[0].Issue.ProjectKey != "PAY" {
		t.Errorf("first row = %+v", rows[0])
	}
}

func TestNoEpicRowsCarryAssessment(t *testing.T) {
	e := setup(t)
	e.open(t)
	is, _ := e.svc.CachedIssue("PAY-17")
	if err := e.st.SaveAssessment(store.Assessment{IssueKey: "PAY-17", EpicKey: NoEpicKey, Verdict: "ready", IssueUpdated: is.Updated}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.svc.NoEpicRows()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.Issue.Key != "PAY-17" {
			continue
		}
		found = true
		if r.Assessment == nil {
			t.Error("PAY-17 has no assessment")
		}
		if r.Stale {
			t.Error("PAY-17 assessment is stale")
		}
	}
	if !found {
		t.Fatal("PAY-17 row missing")
	}
}

func TestTicketNoEpicAssessment(t *testing.T) {
	e := setup(t)
	e.open(t)
	if err := e.st.SaveAssessment(store.Assessment{IssueKey: "PAY-17", EpicKey: NoEpicKey, Verdict: "ready"}); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.Ticket(context.Background(), "PAY-17")
	if err != nil {
		t.Fatal(err)
	}
	if v.Assessment == nil {
		t.Error("no assessment")
	}
}

func TestCachedIssueFindsNoEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	if _, ok := e.svc.CachedIssue("PAY-17"); !ok {
		t.Error("PAY-17 not cached")
	}
}

func TestEpicTypeID(t *testing.T) {
	e := setup(t)
	e.open(t)
	if got := e.svc.EpicTypeID(); got != "10000" {
		t.Errorf("EpicTypeID = %q", got)
	}
	if p := e.svc.Projects(); len(p) == 0 {
		t.Error("no projects")
	}
}

func TestLoadSurvivesNoEpicFailure(t *testing.T) {
	e := setup(t)
	e.fake.FailJQL = map[string]int{"parent is EMPTY": 400}
	e.open(t)
	eps, err := e.svc.Epics()
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 3 {
		t.Errorf("epics = %d, want 3", len(eps))
	}
	if _, err := e.svc.NoEpicRows(); err == nil || !strings.Contains(err.Error(), "tickets with no epic unavailable") {
		t.Errorf("NoEpicRows err = %v", err)
	}
}

func TestLoadNoEpicUnauthorizedKeepsBoard(t *testing.T) {
	e := setup(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	e.fake.FailJQL = map[string]int{"parent is EMPTY": 401}
	e.open(t)
	if _, err := e.svc.NoEpicRows(); !errors.Is(err, jira.ErrUnauthorized) {
		t.Errorf("NoEpicRows err = %v, want ErrUnauthorized", err)
	}
	waitEvent(t, ch, "jira.auth_error")
}

func TestLoadIsTwoStage(t *testing.T) {
	e := setup(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if e.svc.Loading() {
		t.Fatal("Loading() true after OpenBoard returned")
	}
	seen := map[string]bool{}
	for {
		d := waitEvent(t, ch, "load.progress").Data.(map[string]any)
		seen[d["stage"].(string)+":"+d["state"].(string)] = true
		if d["stage"] == "children" && d["state"] == "start" && d["count"] != 3 {
			t.Errorf("children:start count = %v, want 3 epics", d["count"])
		}
		if d["stage"] == "timings" && d["state"] == "done" {
			break
		}
	}
	for _, want := range []string{"projects:start", "projects:done", "epics:start", "epics:done", "children:start", "children:done", "timings:start", "timings:done"} {
		if !seen[want] {
			t.Errorf("missing progress %s", want)
		}
	}
	// Stage 2 events interleave with board.loaded; read until noepic.changed.
	var order []string
	timeout := time.After(5 * time.Second)
loop:
	for {
		select {
		case ev := <-ch:
			switch ev.Type {
			case "board.loaded":
				order = append(order, "board.loaded")
			case "load.progress":
				if d := ev.Data.(map[string]any); d["stage"] == "noepic" {
					order = append(order, "noepic:"+d["state"].(string))
				}
			case "noepic.changed":
				if ev.Data.(map[string]any)["boardId"] != 1 {
					t.Errorf("noepic.changed data = %v", ev.Data)
				}
				order = append(order, "noepic.changed")
				break loop
			}
		case <-timeout:
			t.Fatalf("no noepic.changed; saw %v", order)
		}
	}
	var stage2 []string
	for _, o := range order {
		if o != "board.loaded" {
			stage2 = append(stage2, o)
		}
	}
	if got := strings.Join(stage2, ","); got != "noepic:start,noepic:done,noepic.changed" {
		t.Errorf("stage 2 events = %s", got)
	}
	e.waitNoEpic(t)
	rows, err := e.svc.NoEpicRows()
	if err != nil || len(rows) != 6 {
		t.Fatalf("rows = %d, err %v", len(rows), err)
	}
	if pending, truncated := e.svc.NoEpicStatus(); pending || truncated {
		t.Errorf("status = %v, %v", pending, truncated)
	}
}

func TestLoadNoEpicUsesBoardFilter(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() { e.fake.Boards[0].FilterID = 10001 })
	e.fake.ResetRequests()
	e.open(t)
	got := e.noEpicJQLs()
	if len(got) != 1 || !strings.Contains(got[0], `"jql":"filter = 10001 AND`) {
		t.Fatalf("no-epic searches = %q", got)
	}
	if rows, err := e.svc.NoEpicRows(); err != nil || len(rows) != 6 {
		t.Fatalf("rows = %d, err %v", len(rows), err)
	}
}

func TestLoadNoEpicRetriesProjectScopeOn400(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.Boards[0].FilterID = 10001
		e.fake.FailFilterJQL = true
	})
	e.fake.ResetRequests()
	e.open(t)
	got := e.noEpicJQLs()
	if len(got) != 2 || !strings.Contains(got[0], `"jql":"filter = 10001 AND`) ||
		!strings.Contains(got[1], `"jql":"project in (PAY) AND`) {
		t.Fatalf("no-epic searches = %q", got)
	}
	if rows, err := e.svc.NoEpicRows(); err != nil || len(rows) != 6 {
		t.Fatalf("rows = %d, err %v", len(rows), err)
	}
}

func TestLoadNoEpicFallsBackWithoutConfiguration(t *testing.T) {
	e := setup(t)
	e.fake.ResetRequests()
	e.open(t)
	got := e.noEpicJQLs()
	if len(got) != 1 || !strings.Contains(got[0], `"jql":"project in (PAY) AND`) {
		t.Errorf("no-epic searches = %q, want one project-scoped search", got)
	}
}

func TestLoadNoEpicTruncated(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		for i := range jira.NoEpicLimit + 5 {
			key := fmt.Sprintf("PAY-%d", 5000+i)
			e.fake.Issues[key] = &jiratest.FakeIssue{Key: key, Summary: key, IssueType: "Task", Status: "To Do", StatusCategory: "new", ProjectKey: "PAY", Created: time.Now().Add(time.Duration(i) * time.Second)}
		}
	})
	e.open(t)
	rows, err := e.svc.NoEpicRows()
	if err != nil || len(rows) != jira.NoEpicLimit {
		t.Fatalf("rows = %d, err %v, want %d", len(rows), err, jira.NoEpicLimit)
	}
	if _, truncated := e.svc.NoEpicStatus(); !truncated {
		t.Error("truncated = false")
	}
}

func TestBoardSwitchDiscardsPendingNoEpic(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.Boards = append(e.fake.Boards, jiratest.FakeBoard{ID: 2, Name: "Other", Type: "kanban"})
		e.fake.BoardProjects[2] = []string{"OTH"}
		e.fake.NoEpicGate = make(chan struct{})
	})
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil { // stage 1 done, stage 2 blocked on the gate
		t.Fatal(err)
	}
	if err := e.svc.OpenBoard(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	// Board 2's stage 2 is also gated; release both.
	e.fake.Mutate(func() {
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if e.svc.CurrentBoard() != 2 {
		t.Fatalf("board = %d", e.svc.CurrentBoard())
	}
	rows, err := e.svc.NoEpicRows()
	if err != nil || len(rows) != 0 {
		t.Fatalf("board 2 rows = %d (board 1 leaked?), err %v", len(rows), err)
	}
}

// Both guards are in play: the refresh cancels the first stage-2 context (the
// Canceled short-circuit) and bumps loadSeq (the seq comparison) for the same board.
func TestRefreshWhilePendingDiscardsStaleNoEpic(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if pending, _ := e.svc.NoEpicStatus(); pending {
		t.Error("still pending")
	}
	if rows, err := e.svc.NoEpicRows(); err != nil || len(rows) != 6 {
		t.Errorf("rows = %d, err %v, want 6", len(rows), err)
	}
}

func TestRefreshKeepsNoEpicRows(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pending, _ := e.svc.NoEpicStatus(); !pending {
		t.Error("not pending during refresh")
	}
	if rows, err := e.svc.NoEpicRows(); err != nil || len(rows) != 6 {
		t.Errorf("rows = %d, err %v, want 6 kept", len(rows), err)
	}
	e.fake.Mutate(func() {
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
}

func TestLoadStage1Deadline(t *testing.T) {
	old := loadTimeout
	loadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { loadTimeout = old })
	e := setup(t)
	e.fake.Mutate(func() { e.fake.EpicsGate = make(chan struct{}) })
	t.Cleanup(func() {
		e.fake.Mutate(func() {
			close(e.fake.EpicsGate)
			e.fake.EpicsGate = nil
		})
	})
	err := e.svc.OpenBoard(context.Background(), 1)
	if err == nil || !strings.Contains(err.Error(), "timed out during epics") {
		t.Fatalf("err = %v", err)
	}
	if e.svc.Loading() {
		t.Error("Loading() still true after a timed-out load")
	}
}

func TestLoadStage1DeadlineDuringTimings(t *testing.T) {
	old := loadTimeout
	loadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { loadTimeout = old })
	e := setup(t)
	e.fake.Mutate(func() { e.fake.TimingsGate = make(chan struct{}) })
	t.Cleanup(func() {
		e.fake.Mutate(func() {
			close(e.fake.TimingsGate)
			e.fake.TimingsGate = nil
		})
	})
	err := e.svc.OpenBoard(context.Background(), 1)
	if err == nil || !strings.Contains(err.Error(), "timed out during timings") {
		t.Fatalf("err = %v", err)
	}
	if e.svc.Loading() {
		t.Error("Loading() still true after a timed-out load")
	}
	if e.svc.CurrentBoard() != 0 {
		t.Errorf("board = %d, want 0", e.svc.CurrentBoard())
	}
}

func TestLoadStage1CancelDuringBoardFilter(t *testing.T) {
	e := setup(t)
	// No project keys: later stages make no requests, so only the filter case can notice the dead context.
	e.fake.Mutate(func() {
		e.fake.BoardProjects[1] = nil
		e.fake.FilterGate = make(chan struct{})
	})
	t.Cleanup(func() {
		e.fake.Mutate(func() {
			close(e.fake.FilterGate)
			e.fake.FilterGate = nil
		})
	})
	ch, unsub := e.hub.Subscribe()
	defer unsub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- e.svc.OpenBoard(ctx, 1) }()
	deadline := time.Now().Add(5 * time.Second)
	for inFlight := false; !inFlight; {
		for _, r := range e.fake.Requests() {
			if strings.HasSuffix(r.Path, "/configuration") {
				inFlight = true
			}
		}
		if !inFlight {
			if time.Now().After(deadline) {
				t.Fatal("board configuration request never arrived")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	for _, ev := range drainNoEpicEvents(ch) {
		if ev.Type == "board.loaded" {
			t.Errorf("unexpected %s event after cancelled load", ev.Type)
		}
	}
}

func TestLoadStage2Deadline(t *testing.T) {
	old := loadTimeout
	loadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { loadTimeout = old })
	e := setup(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	t.Cleanup(func() {
		e.fake.Mutate(func() {
			close(e.fake.NoEpicGate)
			e.fake.NoEpicGate = nil
		})
	})
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	_, err := e.svc.NoEpicRows()
	if err == nil || !strings.Contains(err.Error(), "timed out after 2m; the board is loaded without the no-epic list") {
		t.Fatalf("err = %v", err)
	}
}

func TestSuggestGroupsWhilePending(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	t.Cleanup(func() {
		e.fake.Mutate(func() {
			close(e.fake.NoEpicGate)
			e.fake.NoEpicGate = nil
		})
	})
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.svc.SetRunner(&fakeRunner{})
	err := e.svc.SuggestGroups([]string{"PAY-17"})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "still loading") {
		t.Errorf("err = %v", err)
	}
}

func TestCloseCancelsPendingNoEpic(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	t.Cleanup(func() {
		e.fake.Mutate(func() {
			close(e.fake.NoEpicGate)
			e.fake.NoEpicGate = nil
		})
	})
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { e.svc.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not return with stage 2 pending")
	}
}

// A search that started before an attach can return a stale list (JIRA's index
// lags); the attach made while it ran must still win.
func TestNoEpicLandingKeepsConcurrentAttach(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1"); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-17"].ParentKey = "" // the stale search still sees it
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	ne := rowKeys(t, e, NoEpicKey)
	if slices.Contains(ne, "PAY-17") || len(ne) != 5 {
		t.Errorf("noepic = %v, want 5 rows without PAY-17", ne)
	}
	if !slices.Contains(rowKeys(t, e, "PAY-1"), "PAY-17") {
		t.Error("PAY-17 not under PAY-1")
	}
}

// A second refresh while stage 2 is still pending must carry over the markers
// of edits made since the first one, or the new stage 2 resurrects them.
func TestNoEpicMarkersSurviveSecondRefresh(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-17"].ParentKey = "" // the stale search still sees it
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if slices.Contains(rowKeys(t, e, NoEpicKey), "PAY-17") {
		t.Error("PAY-17 resurrected in noepic after the second refresh")
	}
	if !slices.Contains(rowKeys(t, e, "PAY-1"), "PAY-17") {
		t.Error("PAY-17 not under PAY-1")
	}
}

func TestNoEpicLandingKeepsConcurrentPush(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, err := e.svc.CreateDraft(store.Draft{ProjectKey: "PAY", Summary: "Pushed", Priority: "High"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.svc.PushDraft(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		delete(e.fake.Issues, key) // the stale search does not see it yet
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if ne := rowKeys(t, e, NoEpicKey); !slices.Contains(ne, key) || len(ne) != 7 {
		t.Errorf("noepic = %v, want 7 rows including %s", ne, key)
	}
}

func TestNoEpicLandingDropsPushedThenAttached(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, err := e.svc.CreateDraft(store.Draft{ProjectKey: "PAY", Summary: "Pushed", Priority: "High"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.svc.PushDraft(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AttachToEpic(context.Background(), []string{key}, "PAY-1"); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		e.fake.Issues[key].ParentKey = "" // the stale search still sees it
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if slices.Contains(rowKeys(t, e, NoEpicKey), key) {
		t.Errorf("%s still in noepic after being attached", key)
	}
	if !slices.Contains(rowKeys(t, e, "PAY-1"), key) {
		t.Errorf("%s not under PAY-1", key)
	}
}

// drainNoEpicEvents collects the events published up to the quiet moment after
// the stage-2 worker has finished.
func drainNoEpicEvents(ch <-chan events.Event) []events.Event {
	var out []events.Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		case <-time.After(100 * time.Millisecond):
			return out
		}
	}
}

func TestSupersededNoEpicLoadPublishesNothing(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.Boards = append(e.fake.Boards, jiratest.FakeBoard{ID: 2, Name: "Other", Type: "kanban"})
		e.fake.BoardProjects[2] = []string{"OTH"}
		e.fake.NoEpicGate = make(chan struct{})
	})
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.OpenBoard(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	done := 0
	for _, ev := range drainNoEpicEvents(ch) {
		d, ok := ev.Data.(map[string]any)
		if ev.Type == "load.progress" && ok && d["stage"] == "noepic" && d["state"] == "done" {
			done++
			if d["boardId"] != 2 {
				t.Errorf("noepic done for board %v, want 2", d["boardId"])
			}
		}
	}
	if done != 1 {
		t.Errorf("noepic done events = %d, want 1", done)
	}
}

func TestSupersededNoEpicUnauthorizedPublishesNothing(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.FailJQL = map[string]int{"parent is EMPTY": 401}
		e.fake.NoEpicGate = make(chan struct{})
	})
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	auth := 0
	for _, ev := range drainNoEpicEvents(ch) {
		if ev.Type == "jira.auth_error" {
			auth++
		}
	}
	if auth != 1 {
		t.Errorf("jira.auth_error events = %d, want 1 (the current load only)", auth)
	}
}

// doneKeys returns the sorted cached finished-child keys of PAY-1.
func doneKeys(e *env) []string {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	var keys []string
	for _, k := range e.svc.c.done["PAY-1"] {
		keys = append(keys, k.Key)
	}
	slices.Sort(keys)
	return keys
}

// gateDone makes stage 3 block until the returned release is called; the
// gate is also released on cleanup so a failed assertion cannot hang the test.
func gateDone(t *testing.T, e *env) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	e.fake.Mutate(func() { e.fake.DoneGate = gate })
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return release
}

func TestDoneStageLands(t *testing.T) {
	e := setup(t)
	e.fake.DoneGate = make(chan struct{})
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	if pending, _ := e.svc.DoneStatus(); !pending {
		t.Fatal("done stage not pending while gated")
	}
	if slices.Contains(rowKeys(t, e, "PAY-1"), "PAY-6") {
		t.Fatal("finished child is a row")
	}
	close(e.fake.DoneGate)
	waitEvent(t, ch, "done.changed")
	if pending, err := e.svc.DoneStatus(); pending || err != nil {
		t.Fatalf("status = %v, %v", pending, err)
	}
	if got := doneKeys(e); !slices.Equal(got, []string{"PAY-6"}) {
		t.Fatalf("done = %v", got)
	}
	e.svc.mu.Lock()
	tm := e.svc.c.timings["PAY-6"]
	e.svc.mu.Unlock()
	if tm.CycleEnd == nil {
		t.Fatalf("no timing for finished child: %+v", tm)
	}
	if slices.Contains(rowKeys(t, e, "PAY-1"), "PAY-6") {
		t.Fatal("finished child is a row after landing")
	}
}

func TestDoneStageSupersededByRefresh(t *testing.T) {
	e := setup(t)
	release := gateDone(t, e)
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-4"].Status, e.fake.Issues["PAY-4"].StatusCategory = "Done", "done"
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	release()
	e.waitDone(t)
	if got := doneKeys(e); !slices.Equal(got, []string{"PAY-4", "PAY-6"}) {
		t.Fatalf("done = %v", got)
	}
	if slices.Contains(rowKeys(t, e, "PAY-1"), "PAY-4") {
		t.Fatal("finished child is a row")
	}
}

func TestDoneRetainedAcrossSameBoardRefresh(t *testing.T) {
	e := setup(t)
	e.open(t)
	release := gateDone(t, e)
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pending, _ := e.svc.DoneStatus(); !pending {
		t.Fatal("done stage not pending")
	}
	if got := doneKeys(e); !slices.Equal(got, []string{"PAY-6"}) {
		t.Fatalf("retained done = %v", got)
	}
	e.svc.mu.Lock()
	_, ok := e.svc.c.timings["PAY-6"]
	e.svc.mu.Unlock()
	if !ok {
		t.Fatal("retained timing lost")
	}
	release()
	e.waitDone(t)
}

func TestDoneStageFailureKeepsBoard(t *testing.T) {
	e := setup(t)
	e.fake.FailJQL = map[string]int{"statusCategory = Done": 500}
	e.open(t)
	if pending, err := e.svc.DoneStatus(); pending || err == nil {
		t.Fatalf("status = %v, %v", pending, err)
	}
	if eps, err := e.svc.Epics(); err != nil || len(eps) != 3 {
		t.Fatalf("epics = %d, %v", len(eps), err)
	}
	if got := rowKeys(t, e, "PAY-1"); len(got) != 4 {
		t.Fatalf("rows = %v", got)
	}
}

func TestDoneRetentionKeepsFreshTimingOfReopenedTicket(t *testing.T) {
	e := setup(t)
	e.open(t)
	release := gateDone(t, e)
	e.fake.Mutate(func() {
		i := e.fake.Issues["PAY-6"]
		i.Status, i.StatusCategory = "In Progress", "indeterminate"
		i.History = append(i.History, jiratest.FakeStatusChange{At: time.Now().Add(-time.Hour), From: "Done", To: "In Progress"})
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	if pending, _ := e.svc.DoneStatus(); !pending {
		t.Fatal("done stage not pending")
	}
	e.svc.mu.Lock()
	tm, ok := e.svc.c.timings["PAY-6"]
	e.svc.mu.Unlock()
	if !ok || tm.CycleEnd != nil {
		t.Fatalf("PAY-6 timing = %+v, want the fresh open-side timing (no CycleEnd)", tm)
	}
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	if st.Counts.Done != 0 || st.Counts.New+st.Counts.InProgress != len(rows) {
		t.Fatalf("reopened ticket double counted: %+v for %d rows", st.Counts, len(rows))
	}
	release()
	e.waitDone(t)
}

func TestSupersededDoneStagePublishesNothing(t *testing.T) {
	e := setup(t)
	release := gateDone(t, e)
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	release()
	e.waitDone(t)
	n := 0
	for _, ev := range drainNoEpicEvents(ch) {
		if ev.Type == "done.changed" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("done.changed events = %d, want 1 (the current load only)", n)
	}
	if got := doneKeys(e); !slices.Equal(got, []string{"PAY-6"}) {
		t.Errorf("done = %v", got)
	}
}

func TestEpicStatsIncludesDone(t *testing.T) {
	e := setup(t)
	e.open(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.DonePending || st.DoneErr != "" {
		t.Fatalf("pending = %v, err = %q", st.DonePending, st.DoneErr)
	}
	if st.Counts.Done != 1 || st.CycleN != 1 || st.CycleAvgDays == nil {
		t.Fatalf("stats = %+v", st)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	if st.Counts.New+st.Counts.InProgress != len(rows) {
		t.Fatalf("counts = %+v for %d rows", st.Counts, len(rows))
	}
}

func TestEpicStatsPendingWhileStageThreeRuns(t *testing.T) {
	e := setup(t)
	gate := make(chan struct{})
	e.fake.DoneGate = gate
	var once sync.Once
	closeGate := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(closeGate)
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil || !st.DonePending || st.Counts.Done != 0 {
		t.Fatalf("while gated: %+v, %v", st, err)
	}
	closeGate()
	e.waitDone(t)
	st, _ = e.svc.EpicStats("PAY-1")
	if st.DonePending || st.Counts.Done != 1 {
		t.Fatalf("after: %+v", st)
	}
}

func TestEpicStatsKeepRetainedDoneDuringRefresh(t *testing.T) {
	e := setup(t)
	e.open(t)
	release := gateDone(t, e)
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil || st.DonePending || st.Counts.Done != 1 {
		t.Fatalf("while gated: %+v, %v", st, err)
	}
	release()
	e.waitDone(t)
}

func TestEpicStatsHideDoneErrWithRetainedDone(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() { e.fake.FailJQL = map[string]int{"statusCategory = Done": 500} })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.waitDone(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil || st.DonePending || st.DoneErr != "" || st.Counts.Done != 1 {
		t.Fatalf("stats = %+v, %v", st, err)
	}
}

func TestEpicStatsDoneErr(t *testing.T) {
	e := setup(t)
	e.fake.FailJQL = map[string]int{"statusCategory = Done": 500}
	e.open(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.DonePending || st.DoneErr == "" || st.Counts.New+st.Counts.InProgress == 0 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestEpicStatsNewEpicHasNoDone(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-99"] = &jiratest.FakeIssue{
			Key: "PAY-99", Summary: "New epic", IssueType: "Epic", Status: "In Progress",
			StatusCategory: "indeterminate", ProjectKey: "PAY", Updated: time.Now(), Created: time.Now(),
		}
		e.fake.Issues["PAY-100"] = &jiratest.FakeIssue{
			Key: "PAY-100", Summary: "Child", IssueType: "Task", Status: "To Do",
			StatusCategory: "new", ProjectKey: "PAY", ParentKey: "PAY-99", Updated: time.Now(), Created: time.Now(),
		}
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.waitDone(t)
	st, err := e.svc.EpicStats("PAY-99")
	if err != nil {
		t.Fatal(err)
	}
	if st.DonePending || st.Counts.Done != 0 || st.DoneErr != "" {
		t.Fatalf("stats = %+v", st)
	}
}

func TestEpicStatsPendingForEpicNewDuringGatedRefresh(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-99"] = &jiratest.FakeIssue{
			Key: "PAY-99", Summary: "New epic", IssueType: "Epic", Status: "In Progress",
			StatusCategory: "indeterminate", ProjectKey: "PAY", Updated: time.Now(), Created: time.Now(),
		}
	})
	release := gateDone(t, e)
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	st, err := e.svc.EpicStats("PAY-99")
	if err != nil || !st.DonePending {
		t.Fatalf("new epic while gated: %+v, %v", st, err)
	}
	st, err = e.svc.EpicStats("PAY-1")
	if err != nil || st.DonePending || st.Counts.Done != 1 {
		t.Fatalf("retained epic while gated: %+v, %v", st, err)
	}
	err = e.svc.standup(context.Background(), nil, jira.Issue{Key: "PAY-99"})
	if err == nil || !strings.Contains(err.Error(), "still loading") {
		t.Fatalf("standup err = %v", err)
	}
	release()
	e.waitDone(t)
	if st, _ = e.svc.EpicStats("PAY-99"); st.DonePending {
		t.Fatalf("after landing: %+v", st)
	}
}

func TestEpicStatsCoveredEpicWithNoFinishedChildrenNotPending(t *testing.T) {
	e := setup(t)
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-99"] = &jiratest.FakeIssue{
			Key: "PAY-99", Summary: "Empty epic", IssueType: "Epic", Status: "In Progress",
			StatusCategory: "indeterminate", ProjectKey: "PAY", Updated: time.Now(), Created: time.Now(),
		}
	})
	e.open(t)
	e.waitDone(t)
	st, err := e.svc.EpicStats("PAY-99")
	if err != nil || st.DonePending || st.Counts.Done != 0 {
		t.Fatalf("stats = %+v, %v", st, err)
	}
	e.svc.mu.Lock()
	_, covered := e.svc.c.done["PAY-99"]
	e.svc.mu.Unlock()
	if !covered {
		t.Fatal("PAY-99 not recorded as covered")
	}
}

func rowByKey(t *testing.T, e *env, epic, key string) board.Row {
	t.Helper()
	rows, err := e.svc.EpicRows(epic)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Issue.Key == key {
			return r
		}
	}
	t.Fatalf("%s not a row of %s", key, epic)
	return board.Row{}
}

func TestDoneRetentionSkipsReopenedTicketWithoutFreshTiming(t *testing.T) {
	e := setup(t)
	e.open(t)
	release := gateDone(t, e)
	e.fake.Mutate(func() {
		i := e.fake.Issues["PAY-6"]
		i.Status, i.StatusCategory = "To Do", "new"
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	if r := rowByKey(t, e, "PAY-1", "PAY-6"); r.StatusSince != nil {
		t.Fatalf("reopened ticket got the old Done timing: %v", r.StatusSince)
	}
	release()
	e.waitDone(t)
}

func TestDoneStageKeepsOpenSideTimingOfTicketFinishedMeanwhile(t *testing.T) {
	e := setup(t)
	release := gateDone(t, e)
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	before := rowByKey(t, e, "PAY-1", "PAY-7")
	if before.StatusSince == nil {
		t.Fatal("PAY-7 has no open-side timing")
	}
	e.fake.Mutate(func() {
		i := e.fake.Issues["PAY-7"]
		i.Status, i.StatusCategory = "Done", "done"
		i.History = append(i.History, jiratest.FakeStatusChange{At: time.Now().Add(-time.Minute), From: "In Progress", To: "Done"})
	})
	release()
	e.waitDone(t)
	after := rowByKey(t, e, "PAY-1", "PAY-7")
	if after.StatusSince == nil || !after.StatusSince.Equal(*before.StatusSince) || after.DaysInStatus != before.DaysInStatus {
		t.Fatalf("open timing overwritten: before %v/%d after %v/%d", before.StatusSince, before.DaysInStatus, after.StatusSince, after.DaysInStatus)
	}
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	if st.Counts.New+st.Counts.InProgress+st.Counts.Done != len(rows)+1 { // +PAY-6, finished
		t.Fatalf("PAY-7 not counted once: %+v for %d rows", st.Counts, len(rows))
	}
}

func TestDoneRowsSkipTicketMovedToAnotherEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	release := gateDone(t, e)
	e.fake.Mutate(func() {
		i := e.fake.Issues["PAY-6"]
		i.Status, i.StatusCategory, i.ParentKey = "In Progress", "indeterminate", "PAY-3"
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Counts.Done != 0 {
		t.Fatalf("moved ticket still counted done in old epic: %+v", st.Counts)
	}
	release()
	e.waitDone(t)
}

func TestDoneRowsSkipPassedOpenKeys(t *testing.T) {
	e := setup(t)
	e.open(t)
	open := []board.Row{{Issue: jira.Issue{Key: "PAY-6"}}}
	if got := e.svc.doneRows("PAY-1", open); len(got) != 0 {
		t.Fatalf("rows = %d, want PAY-6 skipped", len(got))
	}
}

func TestDoneStageDropsStaleTimingWhenHistoryFails(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.FailBulkChangelog(500)
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.waitDone(t)
	rows := e.svc.doneRows("PAY-1", nil)
	if len(rows) != 1 || rows[0].Issue.Key != "PAY-6" {
		t.Fatalf("done rows = %+v, want PAY-6", rows)
	}
	if rows[0].StatusSince != nil {
		t.Fatalf("PAY-6 kept the previous load's timing: %v", rows[0].StatusSince)
	}
}

func TestDoneRowsSkipTicketMovedToNoEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	release := gateDone(t, e)
	e.fake.Mutate(func() {
		i := e.fake.Issues["PAY-6"]
		i.Status, i.StatusCategory, i.ParentKey = "In Progress", "indeterminate", ""
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	st, err := e.svc.EpicStats("PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Counts.Done != 0 {
		t.Fatalf("no-epic ticket still counted done in old epic: %+v", st.Counts)
	}
	release()
	e.waitDone(t)
}
