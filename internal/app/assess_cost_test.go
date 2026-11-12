package app

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/board"
	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

const someADF = `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Some detail."}]}]}`

func summaryReqs(fr *fakeRunner) (n int) {
	for _, r := range fr.requests() {
		if r.AppendSystem == SummarySystemPrompt {
			n++
		}
	}
	return
}

func TestAssessAllOnlyMissingOrStale(t *testing.T) {
	e := setup(t)
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(&fakeRunner{})
	defer e.svc.Close()
	for _, k := range []string{"PAY-1", "PAY-2"} {
		if err := e.svc.AssessEpic(k, false); err != nil {
			t.Fatal(err)
		}
		waitState(t, e, k, "done")
		waitIdle(t, e)
	}
	fr := &fakeRunner{}
	e.svc.SetRunner(fr)
	if err := e.svc.AssessAll(); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e)
	waitState(t, e, "PAY-3", "done")
	for _, k := range []string{"PAY-1", "PAY-2"} {
		if p := e.svc.AssessStatus().Epics[k]; p.State != "done" {
			t.Fatalf("%s progress = %+v", k, p)
		}
	}
	rs := fr.requests()
	if len(rs) != 2 || fr.assessReqs() != 1 || summaryReqs(fr) != 1 {
		t.Fatalf("requests = %d (assess %d)", len(rs), fr.assessReqs())
	}
	for _, k := range []string{"PAY-1", "PAY-2", "PAY-4", "PAY-9", "PAY-10", "PAY-11"} {
		if strings.Contains(rs[0].Prompt, "### "+k+" ") {
			t.Fatalf("fresh epic ticket %s sent to Claude", k)
		}
	}
	if !strings.Contains(rs[0].Prompt, "### PAY-12 ") {
		t.Fatalf("PAY-3 rows missing: %q", rs[0].Prompt)
	}
}

func TestAssessShortcutEmptyDescription(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	empty := jira.Issue{Key: "PAY-90", Summary: "Empty"}
	full := jira.Issue{Key: "PAY-91", Summary: "Full", DescriptionADF: json.RawMessage(someADF)}
	n, err := e.svc.assessBatch(context.Background(), fr, "PAY-1", []board.Row{{Issue: empty}, {Issue: full}})
	if err != nil || n != 2 {
		t.Fatalf("saved = %d, %v", n, err)
	}
	rs := fr.requests()
	if len(rs) != 1 || !strings.Contains(rs[0].Prompt, "### PAY-91 ") || strings.Contains(rs[0].Prompt, "PAY-90") {
		t.Fatalf("requests = %+v", rs)
	}
	a, _ := e.st.Assessments("PAY-1")
	got := a["PAY-90"]
	if got.Verdict != "not_ready" || got.Reason != "The ticket has no description." ||
		!reflect.DeepEqual(got.Missing, []string{"context", "acceptance_criteria", "clear_ask"}) || got.ContentHash != contentHash(empty) || got.ContentHash == "" {
		t.Fatalf("assessment = %+v", got)
	}
	for {
		ev := waitEvent(t, ch, "assessment.saved")
		if m, ok := ev.Data.(map[string]any); ok && m["issue_key"] == "PAY-90" {
			break
		}
	}

	only := &fakeRunner{}
	n, err = e.svc.assessBatch(context.Background(), only, "PAY-1", []board.Row{{Issue: jira.Issue{Key: "PAY-92"}}})
	if err != nil || n != 1 || len(only.requests()) != 0 {
		t.Fatalf("empty-only batch: n=%d err=%v reqs=%d", n, err, len(only.requests()))
	}
}

func TestAssessShortcutSkipsOnADFError(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	bad := jira.Issue{Key: "PAY-93", Summary: "Bad", DescriptionADF: json.RawMessage(`{not json`)}
	if _, err := e.svc.assessBatch(context.Background(), fr, "PAY-1", []board.Row{{Issue: bad}}); err != nil {
		t.Fatal(err)
	}
	rs := fr.requests()
	if len(rs) != 1 || !strings.Contains(rs[0].Prompt, "### PAY-93 ") {
		t.Fatalf("bad-ADF ticket should reach Claude: %+v", rs)
	}
}

// assessedEpic returns an env whose PAY-3 is assessed and summarised.
func assessedEpic(t *testing.T) *env {
	t.Helper()
	e := setup(t)
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(&fakeRunner{})
	t.Cleanup(e.svc.Close)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	waitIdle(t, e)
	return e
}

func TestSummarySkippedWhenInputsUnchanged(t *testing.T) {
	e := assessedEpic(t)
	fr := &fakeRunner{}
	e.svc.SetRunner(fr)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	p := waitState(t, e, "PAY-3", "done")
	if fr.assessReqs() == 0 || summaryReqs(fr) != 0 || p.Done != p.Total || p.Total == 0 {
		t.Fatalf("assess = %d, summary = %d, progress = %+v", fr.assessReqs(), summaryReqs(fr), p)
	}
	waitIdle(t, e)

	// The skip is an avoided call, not a deferred one: a following
	// missing/stale run makes no requests at all.
	again := &fakeRunner{}
	e.svc.SetRunner(again)
	if err := e.svc.AssessEpic("PAY-3", true); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	waitIdle(t, e)
	if n := len(again.reqs); n != 0 {
		t.Fatalf("follow-up missing/stale run made %d requests, want 0", n)
	}

	flip := &fakeRunner{fn: func(_ context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		if req.AppendSystem != AssessSystemPrompt {
			return defaultRun(req), nil
		}
		return claude.Result{Structured: json.RawMessage(`{"items":[{"key":"PAY-12","verdict":"not_ready","missing":["context"],"reason":"r"}]}`)}, nil
	}}
	e.svc.SetRunner(flip)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	if summaryReqs(flip) != 1 {
		t.Fatalf("summary reqs = %d, want 1", summaryReqs(flip))
	}
}

func TestSummaryMadeWhenNoSummaryExists(t *testing.T) {
	fr := &fakeRunner{}
	e := setup(t)
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(fr)
	t.Cleanup(e.svc.Close)
	assessAllCurrent(t, e, "PAY-3") // verdicts match the fake's, but no summary yet
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	if summaryReqs(fr) != 1 {
		t.Fatalf("summary reqs = %d, want 1", summaryReqs(fr))
	}
}

func TestSummarySkipIgnoresDroppedItems(t *testing.T) {
	e := assessedEpic(t)
	fr := &fakeRunner{fn: func(_ context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		if req.AppendSystem != AssessSystemPrompt {
			return defaultRun(req), nil
		}
		return claude.Result{Structured: json.RawMessage(`{"items":[{"key":"PAY-12","verdict":"ready","missing":[],"reason":"ok"}]}`)}, nil
	}}
	e.svc.SetRunner(fr)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	if summaryReqs(fr) != 0 {
		t.Fatalf("summary reqs = %d, want 0", summaryReqs(fr))
	}
}

func flipRunner() *fakeRunner {
	return &fakeRunner{fn: func(_ context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		if req.AppendSystem != AssessSystemPrompt {
			return defaultRun(req), nil
		}
		return claude.Result{Structured: json.RawMessage(`{"items":[{"key":"PAY-12","verdict":"not_ready","missing":["context"],"reason":"r"}]}`)}, nil
	}}
}

func TestSummaryRegeneratedAfterSingleIssueAssess(t *testing.T) {
	e := assessedEpic(t)
	e.svc.SetRunner(flipRunner())
	if err := e.svc.AssessIssue("PAY-12"); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	waitIdle(t, e)

	fr := flipRunner() // verdict differs from the one the summary was written from
	e.svc.SetRunner(fr)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	if summaryReqs(fr) != 1 {
		t.Fatalf("summary reqs = %d, want 1", summaryReqs(fr))
	}
}

// summaryAfter mutates the board, refreshes, and reports how many summary
// requests an AssessEpic of PAY-3 then makes.
func summaryAfter(t *testing.T, e *env, mutate func()) int {
	t.Helper()
	e.fake.Mutate(mutate)
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.waitDone(t)
	fr := &fakeRunner{}
	e.svc.SetRunner(fr)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	waitIdle(t, e)
	return summaryReqs(fr)
}

func TestSummaryRegeneratedWhenChildLeavesEpic(t *testing.T) {
	e := assessedEpic(t)
	if n := summaryAfter(t, e, func() { e.fake.Issues["PAY-12"].ParentKey = "PAY-1" }); n != 1 {
		t.Fatalf("summary reqs = %d, want 1", n)
	}
}

func TestSummaryRegeneratedWhenEpicTextChanges(t *testing.T) {
	e := assessedEpic(t)
	if n := summaryAfter(t, e, func() { e.fake.Issues["PAY-3"].Summary = "Renamed epic" }); n != 1 {
		t.Fatalf("summary reqs = %d, want 1", n)
	}
}

func TestSummaryInputHashIgnoresReasons(t *testing.T) {
	e := assessedEpic(t)
	h1, err := e.svc.summaryInputHash("PAY-3")
	if err != nil {
		t.Fatal(err)
	}
	as, _ := e.st.Assessments("PAY-3")
	a := as["PAY-12"]
	a.Reason = "reworded"
	if err := e.st.SaveAssessment(a); err != nil {
		t.Fatal(err)
	}
	if h2, _ := e.svc.summaryInputHash("PAY-3"); h2 != h1 {
		t.Fatal("reason change altered the fingerprint")
	}
}

func TestAssessAllResummarizesOutdatedSummary(t *testing.T) {
	e := assessedEpic(t)
	if err := e.st.SaveEpicSummary(store.EpicSummary{EpicKey: "PAY-3", Summary: "old", InputHash: "", CreatedAt: time.Now().Add(-time.Hour).UTC()}); err != nil {
		t.Fatal(err)
	}
	fr := &fakeRunner{}
	e.svc.SetRunner(fr)
	if err := e.svc.AssessAll(); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e)
	waitState(t, e, "PAY-3", "done")
	if summaryReqs(fr) < 1 {
		t.Fatalf("summary reqs = %d, want >= 1", summaryReqs(fr))
	}
	if strings.Contains(assessedKeys(fr), "### PAY-12 ") {
		t.Fatalf("fresh PAY-3 ticket was re-assessed")
	}
}

func TestAssessShortcutSkipsUnsupportedOnly(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	media := jira.Issue{Key: "PAY-94", Summary: "Media", DescriptionADF: json.RawMessage(
		`{"type":"doc","version":1,"content":[{"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"x","type":"file"}}]}]}`)}
	if _, err := e.svc.assessBatch(context.Background(), fr, "PAY-1", []board.Row{{Issue: media}}); err != nil {
		t.Fatal(err)
	}
	rs := fr.requests()
	if len(rs) != 1 || !strings.Contains(rs[0].Prompt, "### PAY-94 ") {
		t.Fatalf("unsupported-only ticket should reach Claude: %+v", rs)
	}
}

func TestSummaryInputHashIgnoresRankOrder(t *testing.T) {
	e := assessedEpic(t)
	h1, err := e.svc.summaryInputHash("PAY-3")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.mu.Lock()
	kids := e.svc.c.children["PAY-3"]
	if len(kids) < 2 {
		e.svc.mu.Unlock()
		t.Fatalf("need at least 2 children, have %d", len(kids))
	}
	slices.Reverse(kids)
	e.svc.mu.Unlock()
	h2, err := e.svc.summaryInputHash("PAY-3")
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatal("rank-only reorder altered the fingerprint")
	}
}
