package app

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
	"github.com/sergiught/jira-refinery/internal/store"
)

var suggestKeyRE = regexp.MustCompile(`(?m)^(\S+) \[`)

func batchKeys(req claude.Request) []string {
	var ks []string
	for _, m := range suggestKeyRE.FindAllStringSubmatch(req.Prompt, -1) {
		ks = append(ks, m[1])
	}
	return ks
}

func suggestResult(v any) claude.Result {
	b, _ := json.Marshal(map[string]any{"suggestions": v})
	return claude.Result{Structured: b}
}

type tk = map[string]string

func noEpicKeys(t *testing.T, e *env) []string {
	t.Helper()
	rows, err := e.svc.NoEpicRows()
	if err != nil {
		t.Fatal(err)
	}
	var ks []string
	for _, r := range rows {
		ks = append(ks, r.Issue.Key)
	}
	return ks
}

func waitSuggest(t *testing.T, e *env, state string) SuggestProgress {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p := e.svc.SuggestStatus(); p.State == state {
			return p
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("suggest never reached %s: %+v", state, e.svc.SuggestStatus())
	return SuggestProgress{}
}

func TestSuggestBatchesAndSaves(t *testing.T) {
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		ks := batchKeys(req)
		return suggestResult([]any{
			map[string]any{"kind": "existing", "epic_key": "PAY-1", "tickets": []tk{{"key": ks[0], "reason": "r"}}},
			map[string]any{"kind": "new", "title": "New", "description_md": "d", "tickets": []tk{{"key": ks[1], "reason": "r"}, {"key": ks[2], "reason": "r"}}},
		}), nil
	}}
	e := setup(t)
	addNoEpicIssues(e, 54) // 6 seeded + 54 = 60
	e.open(t)
	e.svc.SetRunner(fr)
	defer e.svc.Close()
	keys := noEpicKeys(t, e)
	if len(keys) != 60 {
		t.Fatalf("keys = %d", len(keys))
	}
	if err := e.svc.SuggestGroups(keys); err != nil {
		t.Fatal(err)
	}
	p := waitSuggest(t, e, "done")
	if p.Done != 60 || p.Total != 60 {
		t.Fatalf("progress = %+v", p)
	}
	reqs := fr.requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	for _, rq := range reqs {
		for _, k := range []string{"PAY-1", "PAY-2", "PAY-3"} {
			if !strings.Contains(rq.Prompt, k) {
				t.Fatalf("prompt missing epic %s", k)
			}
		}
	}
	sgs, _ := e.st.Suggestions(1)
	if len(sgs) != 4 {
		t.Fatalf("suggestions = %d", len(sgs))
	}
	for _, x := range sgs {
		if x.CreatedAt.IsZero() {
			t.Fatalf("suggestion %d has zero CreatedAt", x.ID)
		}
	}
}

func TestSuggestClearsPrevious(t *testing.T) {
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		return suggestResult([]any{map[string]any{"kind": "new", "title": "T", "tickets": []tk{{"key": batchKeys(req)[0], "reason": "r"}}}}), nil
	}}
	e := withRunner(t, fr)
	keys := noEpicKeys(t, e)
	for i := 0; i < 2; i++ {
		if err := e.svc.SuggestGroups(keys); err != nil {
			t.Fatal(err)
		}
		waitSuggest(t, e, "done")
	}
	if sg, _ := e.st.Suggestions(1); len(sg) != 1 {
		t.Fatalf("suggestions = %d", len(sg))
	}
}

func TestSuggestDropsBadOutput(t *testing.T) {
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		ks := batchKeys(req)
		return suggestResult([]any{
			map[string]any{"kind": "new", "title": "A", "tickets": []tk{{"key": "NOPE-1", "reason": "r"}, {"key": ks[0], "reason": "r"}}},
			map[string]any{"kind": "existing", "epic_key": "PAY-2", "tickets": []tk{{"key": ks[0], "reason": "r"}, {"key": ks[1], "reason": "r"}}},
			map[string]any{"kind": "existing", "epic_key": "PAY-999", "tickets": []tk{{"key": ks[2], "reason": "r"}}},
			map[string]any{"kind": "new", "title": "  ", "tickets": []tk{{"key": ks[3], "reason": "r"}}},
			map[string]any{"kind": "new", "title": "Empty", "tickets": []tk{{"key": "NOPE-2", "reason": "r"}}},
		}), nil
	}}
	e := withRunner(t, fr)
	if err := e.svc.SuggestGroups(noEpicKeys(t, e)); err != nil {
		t.Fatal(err)
	}
	waitSuggest(t, e, "done")
	sg, _ := e.st.Suggestions(1)
	if len(sg) != 2 || len(sg[0].Items) != 1 || len(sg[1].Items) != 1 || sg[0].Items[0].Key == sg[1].Items[0].Key {
		t.Fatalf("suggestions = %+v", sg)
	}
}

func blockingRunner(started chan struct{}, release chan struct{}) *fakeRunner {
	return &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return claude.Result{}, ctx.Err()
		}
		return suggestResult([]any{map[string]any{"kind": "new", "title": "T", "tickets": []tk{{"key": batchKeys(req)[0], "reason": "r"}}}}), nil
	}}
}

func TestSuggestCancel(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	calls := 0
	fr := &fakeRunner{}
	inner := blockingRunner(started, release)
	fr.fn = func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		calls++
		if calls == 1 {
			return suggestResult([]any{map[string]any{"kind": "new", "title": "T", "tickets": []tk{{"key": batchKeys(req)[0], "reason": "r"}}}}), nil
		}
		return inner.fn(ctx, req, on)
	}
	e := setup(t)
	addNoEpicIssues(e, 54)
	e.open(t)
	e.svc.SetRunner(fr)
	defer e.svc.Close()
	if err := e.svc.SuggestGroups(noEpicKeys(t, e)); err != nil {
		t.Fatal(err)
	}
	<-started
	e.svc.CancelSuggest()
	p := waitSuggest(t, e, "cancelled")
	if calls != 2 {
		t.Fatalf("runner calls = %d, want 2", calls)
	}
	if p.Done != 50 {
		t.Fatalf("progress = %+v", p)
	}
	if sg, _ := e.st.Suggestions(1); len(sg) != 1 {
		t.Fatalf("suggestions = %d", len(sg))
	}
}

func TestSuggestBusy(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	e := withRunner(t, blockingRunner(started, release))
	keys := noEpicKeys(t, e)
	if err := e.svc.SuggestGroups(keys); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := e.svc.SuggestGroups(keys); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	waitSuggest(t, e, "done")
}

func TestSuggestSavesUnderStartBoard(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	e := withRunner(t, blockingRunner(started, release))
	e.fake.Mutate(func() {
		e.fake.Boards = append(e.fake.Boards, jiratest.FakeBoard{ID: 2, Name: "PAY board 2", Type: "kanban"})
		e.fake.BoardProjects[2] = []string{"PAY"}
	})
	if err := e.svc.SuggestGroups(noEpicKeys(t, e)); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := e.svc.OpenBoard(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitSuggest(t, e, "done")
	if sg, _ := e.st.Suggestions(1); len(sg) != 1 {
		t.Fatalf("board 1 = %d", len(sg))
	}
	if sg, _ := e.st.Suggestions(2); len(sg) != 0 {
		t.Fatalf("board 2 = %d", len(sg))
	}
}

func TestSuggestPromptHasNoCredentials(t *testing.T) {
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		return suggestResult([]any{}), nil
	}}
	e := withRunner(t, fr)
	if err := e.svc.SuggestGroups(noEpicKeys(t, e)); err != nil {
		t.Fatal(err)
	}
	waitSuggest(t, e, "done")
	for _, rq := range fr.requests() {
		// "tok" is the token setup() gives the test client.
		if strings.Contains(rq.Prompt, "me@example.com") || strings.Contains(rq.Prompt, "tok") {
			t.Fatal("credentials in request")
		}
	}
}

func TestSuggestRestartThenCancel(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	n := 0
	inner := blockingRunner(started, release)
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		n++
		if n == 1 {
			return suggestResult([]any{}), nil
		}
		return inner.fn(ctx, req, on)
	}}
	e := withRunner(t, fr)
	keys := noEpicKeys(t, e)
	if err := e.svc.SuggestGroups(keys); err != nil {
		t.Fatal(err)
	}
	waitSuggest(t, e, "done")
	if err := e.svc.SuggestGroups(keys); err != nil {
		t.Fatal(err)
	}
	<-started
	e.svc.CancelSuggest()
	waitSuggest(t, e, "cancelled")
}

func TestSuggestionsFilterGoneTickets(t *testing.T) {
	e := setup(t)
	e.open(t)
	defer e.svc.Close()
	sg := []store.Suggestion{
		{BoardID: 1, Kind: "existing", EpicKey: "PAY-1", Items: []store.SuggestionItem{{Key: "PAY-17"}, {Key: "PAY-18"}}},
		{BoardID: 1, Kind: "new", Title: "N", Items: []store.SuggestionItem{{Key: "PAY-19"}}},
		{BoardID: 1, Kind: "existing", EpicKey: "PAY-3", Items: []store.SuggestionItem{{Key: "PAY-20"}}},
	}
	if err := e.st.AddSuggestions(1, sg); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-19"}, "PAY-2"); err != nil {
		t.Fatal(err)
	}
	e.fake.Lock()
	delete(e.fake.Issues, "PAY-3")
	e.fake.Unlock()
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Suggestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].EpicKey != "PAY-1" || got[0].EpicSummary == "" ||
		len(got[0].Items) != 1 || got[0].Items[0].Key != "PAY-18" {
		t.Fatalf("got = %+v", got)
	}
	if saved, _ := e.st.Suggestions(1); len(saved) != 3 {
		t.Fatalf("store rows = %d, want 3 (read-only)", len(saved))
	}
}

func TestDismissSuggestion(t *testing.T) {
	e := setup(t)
	e.open(t)
	defer e.svc.Close()
	if err := e.st.AddSuggestions(1, []store.Suggestion{{BoardID: 1, Kind: "new", Title: "N", Items: []store.SuggestionItem{{Key: "PAY-17"}}}}); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Suggestions()
	if len(got) != 1 {
		t.Fatalf("got = %+v", got)
	}
	if err := e.svc.DismissSuggestion(got[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Suggestions(); len(got) != 0 {
		t.Fatalf("after dismiss = %+v", got)
	}
	if err := e.svc.DismissSuggestion(9999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func epicTextRunner(structured string) *fakeRunner {
	return &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		return claude.Result{Structured: json.RawMessage(structured)}, nil
	}}
}

func TestDraftEpicText(t *testing.T) {
	fr := epicTextRunner(`{"title":"Login hardening","description_md":"Make login safer."}`)
	e := withRunner(t, fr)
	got, err := e.svc.DraftEpicText(context.Background(), []string{"PAY-17", "PAY-18", "PAY-17", "NOPE-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got != (EpicText{Title: "Login hardening", DescriptionMD: "Make login safer."}) {
		t.Fatalf("got = %+v", got)
	}
	rq := fr.requests()
	if len(rq) != 1 {
		t.Fatalf("requests = %d", len(rq))
	}
	e.fake.Lock()
	s17, s18 := e.fake.Issues["PAY-17"].Summary, e.fake.Issues["PAY-18"].Summary
	e.fake.Unlock()
	if !strings.Contains(rq[0].Prompt, s17) || !strings.Contains(rq[0].Prompt, s18) {
		t.Fatalf("prompt = %q", rq[0].Prompt)
	}
	if strings.Count(rq[0].Prompt, "PAY-17 [") != 1 {
		t.Fatalf("duplicate key not dropped: %q", rq[0].Prompt)
	}
}

func TestDraftEpicTextRejectsEmpty(t *testing.T) {
	e := withRunner(t, epicTextRunner(`{"title":"  ","description_md":"x"}`))
	if _, err := e.svc.DraftEpicText(context.Background(), []string{"PAY-17"}); !errors.Is(err, errUnusableEpicText) {
		t.Fatalf("err = %v", err)
	}
}

func TestDraftEpicTextUnknownKeys(t *testing.T) {
	e := withRunner(t, epicTextRunner(`{"title":"T","description_md":""}`))
	if _, err := e.svc.DraftEpicText(context.Background(), []string{"NOPE-1", "PAY-1"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
}
