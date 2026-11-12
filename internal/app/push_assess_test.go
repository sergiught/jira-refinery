package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/store"
)

// assessAllCurrent stores a current assessment for the epic itself and every non-draft row of epic.
func assessAllCurrent(t *testing.T, e *env, epic string) {
	t.Helper()
	rows, err := e.svc.EpicRows(epic)
	if err != nil {
		t.Fatal(err)
	}
	self, ok := e.svc.epicSelfRow(epic)
	if !ok {
		t.Fatalf("epic %s not on board", epic)
	}
	for _, r := range append(nonDraft(rows), self) {
		if err := e.st.SaveAssessment(store.Assessment{
			IssueKey: r.Issue.Key, EpicKey: epic, Verdict: "ready",
			AssessedAt: time.Now().UTC(), IssueUpdated: r.Issue.Updated,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func assessedKeys(fr *fakeRunner) string {
	var b strings.Builder
	for _, r := range fr.requests() {
		if r.AppendSystem == AssessSystemPrompt {
			b.WriteString(r.Prompt)
		}
	}
	return b.String()
}

func TestPushEditReassessesEpic(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	ctx := context.Background()
	assessAllCurrent(t, e, "PAY-3")
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Renamed")}, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{}); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	p := assessedKeys(fr)
	if fr.assessReqs() != 1 || !strings.Contains(p, "### PAY-12 —") {
		t.Fatalf("assess reqs = %d, prompt = %q", fr.assessReqs(), p)
	}
	if strings.Count(p, "### PAY-") != 1 {
		t.Fatalf("only the pushed ticket should be assessed: %q", p)
	}
	iss, _ := e.svc.CachedIssue("PAY-12")
	a, _ := e.st.Assessments("PAY-3")
	if !a["PAY-12"].IssueUpdated.Equal(iss.Updated) {
		t.Fatalf("assessment not refreshed: %v vs %v", a["PAY-12"].IssueUpdated, iss.Updated)
	}
}

func TestPushDraftAssessesEpic(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	assessAllCurrent(t, e, "PAY-3")
	id, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "Fresh", DescriptionMD: "Some detail."})
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.svc.PushDraft(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	if p := assessedKeys(fr); fr.assessReqs() != 1 || !strings.Contains(p, "### "+key+" —") || strings.Count(p, "### PAY-") != 1 {
		t.Fatalf("assess reqs = %d, prompt = %q", fr.assessReqs(), p)
	}
}

func TestFailedPushDoesNotAssess(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Renamed")}, true); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() { e.fake.Issues["PAY-12"].Updated = e.fake.Issues["PAY-12"].Updated.Add(time.Hour) })
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{}); !errors.Is(err, ErrStale) {
		t.Fatalf("err = %v", err)
	}
	waitIdle(t, e)
	if _, ok := e.svc.AssessStatus().Epics["PAY-3"]; ok || len(fr.requests()) != 0 {
		t.Fatalf("assessment started after failed push: %+v", e.svc.AssessStatus())
	}
}

func TestPushIgnoresAssessBusy(t *testing.T) {
	release := make(chan struct{})
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return defaultRun(req), nil
	}}
	e := withRunner(t, fr)
	ctx := context.Background()
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	defer close(release)
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Renamed")}, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PushEdit(ctx, "PAY-12", PushOpts{}); err != nil {
		t.Fatalf("push result affected by ErrBusy: %v", err)
	}
	id, _ := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-3", Summary: "Fresh", DescriptionMD: "Some detail."})
	if _, err := e.svc.PushDraft(ctx, id); err != nil {
		t.Fatalf("push result affected by ErrBusy: %v", err)
	}
}

func TestAssessIssueTicket(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	if err := e.svc.AssessIssue("PAY-12"); err != nil {
		t.Fatal(err)
	}
	p := waitState(t, e, "PAY-3", "done")
	if p.Done != 1 || p.Total != 1 {
		t.Fatalf("progress = %+v", p)
	}
	if fr.assessReqs() != 1 || strings.Count(assessedKeys(fr), "### PAY-") != 1 {
		t.Fatalf("prompt = %q", assessedKeys(fr))
	}
	a, _ := e.st.Assessments("PAY-3")
	if a["PAY-12"].Verdict != "ready" || len(a) != 1 {
		t.Fatalf("assessments = %+v", a)
	}
}

func TestAssessIssueEpicItself(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	if err := e.svc.AssessIssue("PAY-3"); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	vs, err := e.svc.Epics()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Epic.Key == "PAY-3" {
			if v.Assessment == nil || v.Assessment.IssueKey != "PAY-3" || v.Stale {
				t.Fatalf("epic view = %+v", v)
			}
			return
		}
	}
	t.Fatal("PAY-3 missing from Epics")
}

func TestAssessIssueUnknownAndBusy(t *testing.T) {
	release := make(chan struct{})
	fr := &fakeRunner{}
	fr.fn = func(ctx context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return defaultRun(req), nil
	}
	e := withRunner(t, fr)
	if err := e.svc.AssessIssue("NOPE-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown = %v", err)
	}
	if err := e.svc.AssessIssue("PAY-12"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AssessIssue("PAY-3"); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy = %v", err)
	}
	close(release)
	waitState(t, e, "PAY-3", "done")
}

func TestAssessIssueNoVerdictFails(t *testing.T) {
	fr := &fakeRunner{}
	fr.fn = func(context.Context, claude.Request, func(claude.Event)) (claude.Result, error) {
		return claude.Result{Structured: []byte(`{"items":[]}`)}, nil
	}
	e := withRunner(t, fr)
	if err := e.svc.AssessIssue("PAY-12"); err != nil {
		t.Fatal(err)
	}
	p := waitState(t, e, "PAY-3", "failed")
	if p.Message != "Claude returned no verdict" {
		t.Fatalf("message = %q", p.Message)
	}
}

func TestCreateNoEpicDraftDefaultsProject(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.svc.CreateDraft(store.Draft{Summary: "x"})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.st.Draft(id)
	if d.ProjectKey != "PAY" || d.EpicKey != "" {
		t.Fatalf("draft = %+v", d)
	}
}

func TestCreateNoEpicDraftUnknownProject(t *testing.T) {
	e := setup(t)
	e.open(t)
	_, err := e.svc.CreateDraft(store.Draft{Summary: "x", ProjectKey: "ZZZ"})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
	_, err = e.svc.CreateDraft(store.Draft{Summary: "x", Kind: "bogus"})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("kind err = %v", err)
	}
	_, err = e.svc.CreateDraft(store.Draft{Summary: "x", TicketKeys: []string{"PAY-17"}})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ticket keys err = %v", err)
	}
}

func TestEpicChildDraftRejectsTicketKeys(t *testing.T) {
	e := setup(t)
	e.open(t)
	_, err := e.svc.CreateDraft(store.Draft{EpicKey: "PAY-1", Summary: "x", TicketKeys: []string{"PAY-17"}})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
	_, err = e.svc.CreateDraft(store.Draft{EpicKey: "PAY-1", Summary: "x", Kind: "epic"})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("kind err = %v", err)
	}
}

func TestEpicDraftForcesEpicType(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.svc.CreateDraft(store.Draft{Summary: "x", Kind: "epic", TicketKeys: []string{"PAY-17"}, IssueTypeID: "10001"})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.st.Draft(id)
	if d.IssueTypeID != "10000" {
		t.Fatalf("draft = %+v", d)
	}
	if _, err := e.svc.PushDraft(context.Background(), id); err != nil {
		t.Fatalf("epic push err = %v", err)
	}
}

func TestPushNoEpicDraft(t *testing.T) {
	e := setup(t)
	e.open(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	id, err := e.svc.CreateDraft(store.Draft{Summary: "Loose", DescriptionMD: "hello"})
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
	if is == nil || is.ParentKey != "" || is.Summary != "Loose" {
		t.Fatalf("issue = %+v", is)
	}
	if d, _ := e.st.Draft(id); d != nil {
		t.Fatal("draft not deleted")
	}
	waitEvent(t, ch, "draft.pushed")
	waitEvent(t, ch, "noepic.changed")
	rows, err := e.svc.NoEpicRows()
	if err != nil || len(rows) == 0 || rows[0].Issue.Key != key {
		t.Fatalf("rows[0] = %+v, err = %v", rows, err)
	}
	if st := e.svc.AssessStatus(); st.Running {
		t.Fatalf("push reassessed: %+v", st)
	}
}

func TestNoEpicDraftOtherProjectIsOrphan(t *testing.T) {
	e := setup(t)
	e.open(t)
	id, err := e.st.CreateDraft(store.Draft{ProjectKey: "OTHER", Summary: "lost", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.svc.EpicRows(OrphansKey)
	if err != nil || len(rows) != 1 || rows[0].DraftID != id {
		t.Fatalf("orphans = %+v, %v", rows, err)
	}
	nr, _ := e.svc.NoEpicRows()
	for _, r := range nr {
		if r.DraftID == id {
			t.Fatal("orphan listed in no-epic rows")
		}
	}
	if _, err := e.svc.PushDraft(context.Background(), id); !errors.Is(err, ErrOrphanedDraft) {
		t.Fatalf("err = %v", err)
	}
}

func TestOnBoardNoEpicDraftIsNotOrphan(t *testing.T) {
	e := setup(t)
	e.open(t)
	if _, err := e.svc.CreateDraft(store.Draft{Summary: "x"}); err != nil {
		t.Fatal(err)
	}
	eps, _ := e.svc.Epics()
	for _, ev := range eps {
		if ev.Epic.Key == OrphansKey {
			t.Fatal("unexpected orphans entry")
		}
	}
}

func TestChatNoEpicTicket(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if _, err := e.svc.Chat("ticket:PAY-17", "hi"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, "chat.done")
	if rs := fr.requests(); len(rs) != 1 || !strings.Contains(rs[0].Prompt, "PAY-17") {
		t.Fatalf("reqs = %+v", rs)
	}
}
