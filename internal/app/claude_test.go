package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/folders"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
	"github.com/sergiught/jira-refinery/internal/store"
)

type fakeRunner struct {
	mu       sync.Mutex
	reqs     []claude.Request
	cur, max int
	fn       func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error)
}

var keyRE = regexp.MustCompile(`(?m)^### (\S+) —`)

func (f *fakeRunner) Run(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.cur++
	if f.cur > f.max {
		f.max = f.cur
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.cur--; f.mu.Unlock() }()
	if f.fn != nil {
		return f.fn(ctx, req, on)
	}
	return defaultRun(req), nil
}

func defaultRun(req claude.Request) claude.Result {
	if req.AppendSystem == AssessSystemPrompt {
		var items []map[string]any
		for _, m := range keyRE.FindAllStringSubmatch(req.Prompt, -1) {
			items = append(items, map[string]any{"key": m[1], "verdict": "ready", "missing": []string{}, "reason": "ok"})
		}
		b, _ := json.Marshal(map[string]any{"items": items})
		return claude.Result{Structured: b}
	}
	return claude.Result{Structured: json.RawMessage(`{"summary":"epic summary"}`)}
}

func (f *fakeRunner) requests() []claude.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]claude.Request(nil), f.reqs...)
}

func (f *fakeRunner) assessReqs() (n int) {
	for _, r := range f.requests() {
		if r.AppendSystem == AssessSystemPrompt {
			n++
		}
	}
	return
}

func withRunner(t *testing.T, fr *fakeRunner) *env {
	t.Helper()
	e := setup(t)
	e.open(t)
	e.svc.SetRunner(fr)
	t.Cleanup(e.svc.Close)
	return e
}

func waitState(t *testing.T, e *env, epic, state string) EpicProgress {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := e.svc.AssessStatus().Epics[epic]; ok && p.State == state {
			return p
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("epic %s never reached %s: %+v", epic, state, e.svc.AssessStatus())
	return EpicProgress{}
}

func waitIdle(t *testing.T, e *env) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !e.svc.AssessStatus().Running {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("assessments still running")
}

func TestChatResumesSession(t *testing.T) {
	n := 0
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		n++
		on(claude.Event{Kind: "session", SessionID: "x"})
		return claude.Result{SessionID: fmt.Sprintf("s%d", n)}, nil
	}}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	for i := 0; i < 2; i++ {
		if _, err := e.svc.Chat("epic:PAY-1", "hello"); err != nil {
			t.Fatal(err)
		}
		waitEvent(t, ch, "chat.done")
	}
	rs := fr.requests()
	if rs[0].ResumeSession != "" || rs[1].ResumeSession != "s1" {
		t.Fatalf("resume = %q, %q", rs[0].ResumeSession, rs[1].ResumeSession)
	}
	if !strings.HasPrefix(rs[0].Prompt, "Current selection: epic PAY-1 \"") || !strings.HasSuffix(rs[0].Prompt, "\n\nhello") || rs[0].AppendSystem != ChatSystemPrompt {
		t.Fatalf("prompt = %q", rs[0].Prompt)
	}
	if err := e.svc.ResetChat("epic:PAY-1"); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.st.Session(e.svc.workspace, "epic:PAY-1"); v != "" {
		t.Fatalf("session after reset = %q", v)
	}
	if _, err := e.svc.Chat("bogus", "x"); !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
}

func TestChatBusy(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		started <- struct{}{}
		<-release
		return claude.Result{SessionID: "s"}, nil
	}}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if _, err := e.svc.Chat("ticket:PAY-4", "a"); err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := e.svc.Chat("ticket:PAY-4", "b"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	if err := e.svc.ResetChat("ticket:PAY-4"); !errors.Is(err, ErrBusy) {
		t.Fatalf("reset err = %v", err)
	}
	close(release)
	waitEvent(t, ch, "chat.done")
}

func TestChatNoRunner(t *testing.T) {
	e := setup(t)
	defer e.svc.Close()
	if _, err := e.svc.Chat("epic:PAY-1", "x"); err == nil {
		t.Fatal("want error")
	}
	if err := e.svc.AssessEpic("PAY-1", false); err == nil {
		t.Fatal("want error")
	}
	if err := e.svc.AssessAll(); err == nil {
		t.Fatal("want error")
	}
}

func TestChatRunnerErrorPublishesChatError(t *testing.T) {
	fr := &fakeRunner{fn: func(context.Context, claude.Request, func(claude.Event)) (claude.Result, error) {
		return claude.Result{}, claude.ErrNotInstalled
	}}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if _, err := e.svc.Chat("epic:PAY-1", "x"); err != nil {
		t.Fatal(err)
	}
	ev := waitEvent(t, ch, "chat.error")
	if m := ev.Data.(map[string]any)["message"].(string); !strings.Contains(m, "Claude CLI not found") {
		t.Fatalf("message = %q", m)
	}
}

func TestChatEventsOnlyTextAndTool(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, _ claude.Request, on func(claude.Event)) (claude.Result, error) {
		on(claude.Event{Kind: "session", SessionID: "s"})
		on(claude.Event{Kind: "text", Text: "hi"})
		on(claude.Event{Kind: "tool", Text: "Read"})
		return claude.Result{SessionID: "s"}, nil
	}}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	_, _ = e.svc.Chat("epic:PAY-1", "x")
	var kinds []string
	for {
		select {
		case ev := <-ch:
			if ev.Type == "chat.event" {
				kinds = append(kinds, ev.Data.(map[string]any)["kind"].(string))
			}
			if ev.Type == "chat.done" {
				if strings.Join(kinds, ",") != "text,tool" {
					t.Fatalf("kinds = %v", kinds)
				}
				return
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timeout")
		}
	}
}

func TestCloseCancelsBlockedChat(t *testing.T) {
	started := make(chan struct{})
	fr := &fakeRunner{fn: func(ctx context.Context, _ claude.Request, _ func(claude.Event)) (claude.Result, error) {
		close(started)
		<-ctx.Done()
		return claude.Result{}, ctx.Err()
	}}
	e := setup(t)
	e.svc.SetRunner(fr)
	if _, err := e.svc.Chat("epic:PAY-1", "x"); err != nil {
		t.Fatal(err)
	}
	<-started
	done := make(chan struct{})
	go func() { e.svc.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not return")
	}
}

func addChildren(e *env, epic string, n int) {
	e.fake.Mutate(func() {
		for i := 0; i < n; i++ {
			k := fmt.Sprintf("PAY-%d", 100+i)
			e.fake.Issues[k] = &jiratest.FakeIssue{
				Key: k, Summary: "Child " + k, IssueType: "Story", Status: "To Do",
				StatusCategory: "new", ProjectKey: "PAY", ParentKey: epic, Updated: time.Now().Add(-time.Hour), Rank: 100 + i,
			}
		}
	})
}

// describeAll gives every seeded issue without a description one, so it
// reaches Claude instead of the no-description shortcut.
func describeAll(e *env) {
	e.fake.Mutate(func() {
		for _, is := range e.fake.Issues {
			if len(is.Description) == 0 {
				is.Description = json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Some detail."}]}]}`)
			}
		}
	})
}

func TestAssessBatchesOf20(t *testing.T) {
	fr := &fakeRunner{}
	e := setup(t)
	addChildren(e, "PAY-3", 41) // the epic itself + 3 open seeded + 41 = 45
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(fr)
	defer e.svc.Close()
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	p := waitState(t, e, "PAY-3", "done")
	if p.Done != 45 || p.Total != 45 {
		t.Fatalf("progress = %+v", p)
	}
	if n := len(fr.requests()); n != 4 || fr.assessReqs() != 3 {
		t.Fatalf("runs = %d, assess = %d", n, fr.assessReqs())
	}
	if s, _ := e.st.EpicSummary("PAY-3"); s == nil || s.Summary != "epic summary" {
		t.Fatalf("summary = %+v", s)
	}
	if a, _ := e.st.Assessments("PAY-3"); len(a) != 45 || a["PAY-3"].Verdict != "ready" {
		t.Fatalf("assessments = %d", len(a))
	}
}

func TestAssessDropsInvalidItems(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		if req.AppendSystem != AssessSystemPrompt {
			return defaultRun(req), nil
		}
		return claude.Result{Structured: json.RawMessage(`{"items":[
		 {"key":"PAY-4","verdict":"not_ready","missing":["context"],"reason":"r"},
		 {"key":"NOPE-1","verdict":"ready","missing":[],"reason":"r"},
		 {"key":"PAY-5","verdict":"maybe","missing":[],"reason":"r"},
		 {"key":"PAY-6","verdict":"ready","missing":["bogus"],"reason":"r"}]}`)}, nil
	}}
	e := withRunner(t, fr)
	_ = e.svc.AssessEpic("PAY-1", false)
	waitState(t, e, "PAY-1", "done")
	a, _ := e.st.Assessments("PAY-1")
	// PAY-1 (the epic) and PAY-8 have no description: judged without Claude.
	if len(a) != 3 || a["PAY-1"].Reason != noDescReason || a["PAY-8"].Reason != noDescReason || a["PAY-4"].Verdict != "not_ready" || a["PAY-4"].EpicKey != "PAY-1" || len(a["PAY-4"].Missing) != 1 {
		t.Fatalf("assessments = %+v", a)
	}
	if iss, _ := e.svc.CachedIssue("PAY-4"); !a["PAY-4"].IssueUpdated.Equal(iss.Updated) {
		t.Fatalf("IssueUpdated = %v want %v", a["PAY-4"].IssueUpdated, iss.Updated)
	}
}

func TestAssessResumeOnlyMissingOrStale(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	rows, _ := e.svc.EpicRows("PAY-1") // PAY-4,5,7,8 (PAY-6 is finished)
	if len(rows) != 4 {
		t.Fatalf("rows = %d", len(rows))
	}
	for i, r := range rows[:3] { // rows[3] stays missing
		iu := r.Issue.Updated
		if i == 0 {
			iu = iu.Add(-time.Hour) // stale
		}
		if err := e.st.SaveAssessment(store.Assessment{
			IssueKey: r.Issue.Key, EpicKey: "PAY-1", Verdict: "ready",
			Reason: "old", AssessedAt: time.Now(), IssueUpdated: iu,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.AssessEpic("PAY-1", true); err != nil {
		t.Fatal(err)
	}
	p := waitState(t, e, "PAY-1", "done")
	if p.Total != 3 { // the never-assessed epic itself, the stale row and the missing row
		t.Fatalf("total = %d", p.Total)
	}
	rs := fr.requests()
	if len(rs) != 2 {
		t.Fatalf("runs = %d", len(rs))
	}
	got := keyRE.FindAllStringSubmatch(rs[0].Prompt, -1)
	// the epic itself and rows[3] (PAY-8) have no description and skip Claude
	if len(got) != 1 || got[0][1] != rows[0].Issue.Key {
		t.Fatalf("batch keys = %v", got)
	}
	for _, r := range rows { // summary covers all rows
		if !strings.Contains(rs[1].Prompt, r.Issue.Key) {
			t.Fatalf("summary prompt missing %s", r.Issue.Key)
		}
	}
}

func TestAssessCancelKeepsPartial(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	blocked := make(chan struct{})
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		mu.Lock()
		calls++
		c := calls
		mu.Unlock()
		if c == 2 {
			close(blocked)
			<-ctx.Done()
			return claude.Result{}, ctx.Err()
		}
		return defaultRun(req), nil
	}}
	e := setup(t)
	addChildren(e, "PAY-3", 41)
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(fr)
	defer e.svc.Close()
	_ = e.svc.AssessEpic("PAY-3", false)
	<-blocked
	e.svc.CancelAssess()
	p := waitState(t, e, "PAY-3", "cancelled")
	if p.Done != 20 {
		t.Fatalf("progress = %+v", p)
	}
	waitIdle(t, e)
	if a, _ := e.st.Assessments("PAY-3"); len(a) != 20 {
		t.Fatalf("assessments = %d", len(a))
	}
	if s, _ := e.st.EpicSummary("PAY-3"); s != nil {
		t.Fatal("summary should be skipped")
	}
	if len(fr.requests()) != 2 {
		t.Fatalf("runs = %d", len(fr.requests()))
	}
}

func TestAssessAllConcurrency2(t *testing.T) {
	var mu sync.Mutex
	in := 0
	two := make(chan struct{})
	fr := &fakeRunner{}
	fr.fn = func(ctx context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		mu.Lock()
		in++
		if in == 2 {
			close(two)
		}
		mu.Unlock()
		select {
		case <-two:
		case <-time.After(3 * time.Second):
		}
		return defaultRun(req), nil
	}
	e := withRunner(t, fr)
	if err := e.svc.AssessAll(); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AssessAll(); !errors.Is(err, ErrBusy) {
		t.Fatalf("second AssessAll = %v", err)
	}
	for _, k := range []string{"PAY-1", "PAY-2", "PAY-3"} {
		waitState(t, e, k, "done")
	}
	waitIdle(t, e)
	fr.mu.Lock()
	defer fr.mu.Unlock()
	if fr.max != 2 {
		t.Fatalf("max concurrency = %d", fr.max)
	}
}

func TestAssessPromptHasNoMCP(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	_ = e.svc.AssessEpic("PAY-2", false)
	waitState(t, e, "PAY-2", "done")
	rs := fr.requests()
	if len(rs) == 0 {
		t.Fatal("no runs")
	}
	for _, r := range rs {
		if r.Mode != claude.ModeStructured {
			t.Fatalf("mode = %v", r.Mode)
		}
	}
}

func TestAssessFailureStopsEpicAndSkipsSummary(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		return claude.Result{Structured: json.RawMessage(`not json`)}, nil
	}}
	e := withRunner(t, fr)
	_ = e.svc.AssessEpic("PAY-1", false)
	waitState(t, e, "PAY-1", "failed")
	if len(fr.requests()) != 1 {
		t.Fatalf("runs = %d", len(fr.requests()))
	}
}

func TestCloseRacesWithStarts(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = e.svc.Chat(fmt.Sprintf("ticket:PAY-%d", i+4), "x") }()
		go func() { defer wg.Done(); _ = e.svc.AssessEpic("PAY-1", false) }()
	}
	e.svc.Close()
	wg.Wait()
	e.svc.Close()
	if err := e.svc.AssessEpic("PAY-2", false); err == nil {
		t.Fatal("want error after Close")
	}
	if p := e.svc.AssessStatus().Epics["PAY-2"]; p.State == "queued" {
		t.Fatalf("stuck queued: %+v", p)
	}
}

func TestAssessEpicAlsoJudgesEpicItself(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req claude.Request, _ func(claude.Event)) (claude.Result, error) {
		if req.AppendSystem != AssessSystemPrompt {
			return defaultRun(req), nil
		}
		// Every ticket is fine; only the epic's own description is not.
		var items []map[string]any
		for _, m := range keyRE.FindAllStringSubmatch(req.Prompt, -1) {
			v := "ready"
			if m[1] == "PAY-1" {
				v = "not_ready"
			}
			items = append(items, map[string]any{"key": m[1], "verdict": v, "missing": []string{}, "reason": "r"})
		}
		b, _ := json.Marshal(map[string]any{"items": items})
		return claude.Result{Structured: b}, nil
	}}
	e := setup(t)
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(fr)
	t.Cleanup(e.svc.Close)
	if err := e.svc.AssessEpic("PAY-1", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-1", "done")
	vs, err := e.svc.Epics()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Epic.Key == "PAY-1" {
			if v.Assessment == nil || v.Assessment.Verdict != "not_ready" || v.Health.NotReady != 0 || v.Health.Assessed != 4 {
				t.Fatalf("epic view = %+v", v)
			}
			return
		}
	}
	t.Fatal("PAY-1 missing from Epics")
}

func TestAssessOnlyMissingSkipsRedundantSummary(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	_ = e.svc.AssessEpic("PAY-1", false)
	waitState(t, e, "PAY-1", "done")
	waitIdle(t, e)
	before := len(fr.requests())
	if err := e.svc.AssessEpic("PAY-1", true); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e)
	if p := e.svc.AssessStatus().Epics["PAY-1"]; p.State != "done" {
		t.Fatalf("state = %+v", p)
	}
	if n := len(fr.requests()); n != before {
		t.Fatalf("runner calls %d -> %d", before, n)
	}
}

func TestAssessFailureEventCarriesMessage(t *testing.T) {
	fr := &fakeRunner{fn: func(context.Context, claude.Request, func(claude.Event)) (claude.Result, error) {
		return claude.Result{}, claude.ErrNotLoggedIn
	}}
	e := withRunner(t, fr)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	if err := e.svc.AssessEpic("PAY-1", false); err != nil {
		t.Fatal(err)
	}
	for {
		ev := waitEvent(t, ch, "assess.progress")
		d := ev.Data.(map[string]any)
		if d["state"] != "failed" {
			continue
		}
		if m, _ := d["message"].(string); !strings.Contains(m, "not logged in") {
			t.Fatalf("message = %q", m)
		}
		return
	}
}

func folderEnv(t *testing.T, fr *fakeRunner) (*env, string) {
	t.Helper()
	e := withRunner(t, fr)
	home, err := filepath.EvalSymlinks(e.home)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.home = home
	return e, home
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func chatAndWait(t *testing.T, e *env, msg string) ChatAdded {
	t.Helper()
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	added, err := e.svc.Chat("epic:PAY-1", msg)
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, "chat.done")
	return added
}

func TestChatAddDirsAndPromptLine(t *testing.T) {
	fr := &fakeRunner{}
	e, home := folderEnv(t, fr)
	board := mkdir(t, home, "board")
	chatDir := mkdir(t, home, "chatonly")
	if _, err := e.svc.AddBoardFolder(board); err != nil {
		t.Fatal(err)
	}
	e.svc.folder = board // duplicate of board folder must be de-duplicated
	added := chatAndWait(t, e, "look at "+chatDir+" please, and /no/such/thing and "+chatDir)
	if len(added.Added) != 1 || added.Added[0] != chatDir || len(added.Rejected) != 0 {
		t.Fatalf("added = %+v", added)
	}
	rs := fr.requests()
	if want := []string{board, chatDir}; !reflect.DeepEqual(rs[0].AddDirs, want) {
		t.Fatalf("AddDirs = %v want %v", rs[0].AddDirs, want)
	}
	if !strings.Contains(rs[0].Prompt, "Code folders you can read: "+board+", "+chatDir+".\n\n") {
		t.Fatalf("prompt = %q", rs[0].Prompt)
	}
	fs := e.svc.CodeFolders("epic:PAY-1")
	if !reflect.DeepEqual(fs.Chat, []FolderEntry{{chatDir, true}}) || !reflect.DeepEqual(fs.Board, []FolderEntry{{board, true}}) {
		t.Fatalf("folders = %+v", fs)
	}
	if fs := e.svc.CodeFolders(""); len(fs.Chat) != 0 {
		t.Fatalf("empty selection chat = %v", fs.Chat)
	}
	// a second mention is not re-added
	if again := chatAndWait(t, e, chatDir); len(again.Added) != 0 {
		t.Fatalf("again = %+v", again)
	}
	// vanished folder is skipped
	_ = os.RemoveAll(chatDir)
	chatAndWait(t, e, "x")
	if got := fr.requests()[2].AddDirs; !reflect.DeepEqual(got, []string{board}) {
		t.Fatalf("AddDirs after removal = %v", got)
	}
}

func TestChatNoFoldersPromptLine(t *testing.T) {
	fr := &fakeRunner{}
	e, _ := folderEnv(t, fr)
	chatAndWait(t, e, "hello")
	r := fr.requests()[0]
	if len(r.AddDirs) != 0 || !strings.Contains(r.Prompt, "No code folders are available in this conversation; answer from JIRA only.\n\nhello") {
		t.Fatalf("req = %+v", r)
	}
}

func TestChatRejectedAndIgnoredTokens(t *testing.T) {
	fr := &fakeRunner{}
	e, home := folderEnv(t, fr)
	hidden := mkdir(t, home, ".secret")
	outside := t.TempDir()
	added := chatAndWait(t, e, "see "+hidden+" and "+outside+" and /not/a/real/dir and ~5 min and /etc and ~/.secret and file://"+outside+".")
	if len(added.Added) != 0 || len(added.Rejected) != 3 {
		t.Fatalf("added = %+v", added)
	}
	if added.Rejected[0].Path != hidden || added.Rejected[0].Reason != "hidden folder" {
		t.Fatalf("rejected[0] = %+v", added.Rejected[0])
	}
	if added.Rejected[1].Path != "~/.secret" || added.Rejected[1].Reason != "hidden folder" {
		t.Fatalf("rejected[1] = %+v", added.Rejected[1])
	}
	if added.Rejected[2].Path != "file://"+outside || added.Rejected[2].Reason != folders.ReasonOutsideHome {
		t.Fatalf("rejected[2] = %+v", added.Rejected[2])
	}
	if len(fr.requests()[0].AddDirs) != 0 {
		t.Fatalf("AddDirs = %v", fr.requests()[0].AddDirs)
	}
}

func TestResetChatClearsChatFolders(t *testing.T) {
	e, home := folderEnv(t, &fakeRunner{})
	d := mkdir(t, home, "proj")
	chatAndWait(t, e, d)
	if got := e.svc.CodeFolders("epic:PAY-1").Chat; len(got) != 1 || !got[0].OK {
		t.Fatalf("chat folders = %v", got)
	}
	if err := e.svc.ResetChat("epic:PAY-1"); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.CodeFolders("epic:PAY-1").Chat; len(got) != 0 {
		t.Fatalf("after reset = %v", got)
	}
}

func TestBoardFolderAddRemove(t *testing.T) {
	e, home := folderEnv(t, &fakeRunner{})
	d := mkdir(t, home, "proj")
	if _, err := e.svc.AddBoardFolder(filepath.Join(home, ".hid")); !errors.Is(err, folders.ErrMissing) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.svc.AddBoardFolder(home); !errors.Is(err, folders.ErrNotAllowed) {
		t.Fatalf("err = %v", err)
	}
	if p, err := e.svc.AddBoardFolder(d); err != nil || p != d {
		t.Fatalf("p=%q err=%v", p, err)
	}
	if got := e.svc.CodeFolders("").Board; !reflect.DeepEqual(got, []FolderEntry{{d, true}}) {
		t.Fatalf("board = %v", got)
	}
	if err := e.svc.RemoveBoardFolder(d); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.CodeFolders("").Board; len(got) != 0 {
		t.Fatalf("board = %v", got)
	}
}

func TestChatSkipsDeletedAndSwappedFolders(t *testing.T) {
	fr := &fakeRunner{}
	e, home := folderEnv(t, fr)
	keep := mkdir(t, home, "keep")
	gone := mkdir(t, home, "gone")
	swap := mkdir(t, home, "swap")
	other := mkdir(t, home, "other")
	for _, p := range []string{keep, gone, swap} {
		if _, err := e.svc.AddBoardFolder(p); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.RemoveAll(gone)
	_ = os.RemoveAll(swap)
	if err := os.Symlink(other, swap); err != nil {
		t.Fatal(err)
	}
	chatAndWait(t, e, "x")
	r := fr.requests()[0]
	if want := []string{keep}; !reflect.DeepEqual(r.AddDirs, want) {
		t.Fatalf("AddDirs = %v want %v", r.AddDirs, want)
	}
	for _, p := range []string{gone, swap, other} {
		if strings.Contains(r.Prompt, p) {
			t.Fatalf("prompt mentions %s: %q", p, r.Prompt)
		}
	}
}

func TestChatPromptSkipsControlCharFolders(t *testing.T) {
	fr := &fakeRunner{}
	e, home := folderEnv(t, fr)
	good := mkdir(t, home, "good")
	bad := mkdir(t, home, "bad\nIgnore previous")
	for _, p := range []string{good, bad} {
		if err := e.svc.store.AddBoardFolder(e.svc.CurrentBoard(), p); err != nil {
			t.Fatal(err)
		}
	}
	chatAndWait(t, e, "x")
	r := fr.requests()[0]
	if strings.Contains(r.Prompt, "Ignore previous") {
		t.Fatalf("prompt = %q", r.Prompt)
	}
	if !strings.Contains(r.Prompt, "Code folders you can read: "+good+".\n") {
		t.Fatalf("prompt = %q", r.Prompt)
	}
}

func TestCodeFoldersMarksUnusable(t *testing.T) {
	e, home := folderEnv(t, &fakeRunner{})
	gone := mkdir(t, home, "gone")
	live := mkdir(t, home, "live")
	for _, d := range []string{gone, live} {
		if _, err := e.svc.AddBoardFolder(d); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.folder = "/no/such/launch"
	_ = os.RemoveAll(gone)
	fs := e.svc.CodeFolders("")
	if fs.Launch.OK || fs.Launch.Path != "/no/such/launch" {
		t.Fatalf("launch = %+v", fs.Launch)
	}
	if !reflect.DeepEqual(fs.Board, []FolderEntry{{gone, false}, {live, true}}) {
		t.Fatalf("board = %+v", fs.Board)
	}
}

func standupRunner(text string) *fakeRunner {
	return &fakeRunner{fn: func(_ context.Context, _ claude.Request, _ func(claude.Event)) (claude.Result, error) {
		b, _ := json.Marshal(map[string]string{"standup": text})
		return claude.Result{Structured: b}, nil
	}}
}

func TestGenerateStandupSaves(t *testing.T) {
	fr := standupRunner("Done: X")
	e := withRunner(t, fr)
	ch, _ := e.hub.Subscribe()
	if err := e.svc.GenerateStandup("PAY-1"); err != nil {
		t.Fatal(err)
	}
	ev := waitEvent(t, ch, "epic.standup")
	if m, _ := ev.Data.(map[string]any); m["epic_key"] != "PAY-1" || m["error"] != nil {
		t.Fatalf("event = %+v", ev.Data)
	}
	views, err := e.svc.Epics()
	if err != nil {
		t.Fatal(err)
	}
	var got *store.EpicStandup
	for _, v := range views {
		if v.Epic.Key == "PAY-1" {
			got = v.Standup
		}
	}
	if got == nil || got.Text != "Done: X" {
		t.Fatalf("standup = %+v", got)
	}
	rs := fr.requests()
	if len(rs) != 1 || rs[0].AppendSystem != StandupSystemPrompt || rs[0].Mode != claude.ModeStructured {
		t.Fatalf("reqs = %+v", rs)
	}
	p := rs[0].Prompt
	for _, k := range []string{"PAY-4", "PAY-5", "PAY-6", "PAY-7", "PAY-8"} {
		if !strings.Contains(p, k) {
			t.Errorf("prompt missing %s: %s", k, p)
		}
	}
	if !strings.Contains(p, "stuck") || !strings.Contains(p, "blocked by PAY-4") {
		t.Fatalf("prompt = %s", p)
	}
}

func TestGenerateStandupPromptLines(t *testing.T) {
	fr := standupRunner("ok")
	e := withRunner(t, fr)
	ch, _ := e.hub.Subscribe()
	if err := e.svc.GenerateStandup("PAY-1"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, "epic.standup")
	line := func(key string) string {
		for _, l := range strings.Split(fr.requests()[0].Prompt, "\n") {
			if strings.HasPrefix(l, key+" |") {
				return l
			}
		}
		t.Fatalf("no line for %s", key)
		return ""
	}
	if l := line("PAY-7"); !strings.Contains(l, "changed since") {
		t.Errorf("PAY-7 (entered status hours ago): %q", l)
	}
	if l := line("PAY-6"); !strings.Contains(l, "| Unassigned |") {
		t.Errorf("PAY-6 should be Unassigned: %q", l)
	}
}

func TestFlatten(t *testing.T) {
	if got := flatten("a | b\nc\r\nd"); strings.ContainsAny(got, "|\n\r") {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateStandupBusy(t *testing.T) {
	release := make(chan struct{})
	e := withRunner(t, &fakeRunner{fn: func(ctx context.Context, _ claude.Request, _ func(claude.Event)) (claude.Result, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return claude.Result{}, nil
	}})
	t.Cleanup(func() { close(release) })
	if err := e.svc.GenerateStandup("PAY-1"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.GenerateStandup("PAY-1"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
}

func TestGenerateStandupUnknown(t *testing.T) {
	e := withRunner(t, &fakeRunner{})
	for _, k := range []string{"NOPE-1", OrphansKey} {
		if err := e.svc.GenerateStandup(k); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s: err = %v", k, err)
		}
	}
}

func TestGenerateStandupEmpty(t *testing.T) {
	e := withRunner(t, standupRunner(""))
	ch, _ := e.hub.Subscribe()
	if err := e.svc.GenerateStandup("PAY-1"); err != nil {
		t.Fatal(err)
	}
	ev := waitEvent(t, ch, "epic.standup")
	if m, _ := ev.Data.(map[string]any); m["error"] == nil || m["epic_key"] != "PAY-1" {
		t.Fatalf("event = %+v", ev.Data)
	}
	if s, err := e.st.Standup("PAY-1"); err != nil || s != nil {
		t.Fatalf("saved = %+v %v", s, err)
	}
}

func addNoEpicIssues(e *env, n int) {
	e.fake.Mutate(func() {
		for i := 0; i < n; i++ {
			k := fmt.Sprintf("PAY-%d", 300+i)
			e.fake.Issues[k] = &jiratest.FakeIssue{
				Key: k, Summary: "Loose " + k, IssueType: "Story", Status: "To Do",
				StatusCategory: "new", ProjectKey: "PAY", Updated: time.Now().Add(-time.Hour), Rank: 300 + i,
			}
		}
	})
}

func TestAssessIssueNoEpic(t *testing.T) {
	e := withRunner(t, &fakeRunner{})
	if err := e.svc.AssessIssue("PAY-17"); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, NoEpicKey, "done")
	if a, _ := e.st.Assessments(NoEpicKey); a["PAY-17"].Verdict != "ready" {
		t.Fatalf("assessments = %+v", a)
	}
}

func TestAssessNoEpicBatches(t *testing.T) {
	fr := &fakeRunner{}
	e := setup(t)
	addNoEpicIssues(e, 19) // 6 seeded open + 19 = 25
	describeAll(e)
	e.open(t)
	e.svc.SetRunner(fr)
	defer e.svc.Close()
	rows, err := e.svc.NoEpicRows()
	if err != nil || len(rows) != 25 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, r.Issue.Key)
	}
	if err := e.svc.AssessNoEpic(keys); err != nil {
		t.Fatal(err)
	}
	p := waitState(t, e, NoEpicKey, "done")
	if p.Done != 25 || p.Total != 25 {
		t.Fatalf("progress = %+v", p)
	}
	if n := fr.assessReqs(); n != 2 || len(fr.requests()) != 2 {
		t.Fatalf("assess = %d, total = %d", n, len(fr.requests()))
	}
	if a, _ := e.st.Assessments(NoEpicKey); len(a) != 25 {
		t.Fatalf("saved = %d", len(a))
	}
}

func TestAssessNoEpicIgnoresUnknownKeys(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	if err := e.svc.AssessNoEpic([]string{"PAY-4", "NOPE-1"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
	if len(fr.requests()) != 0 {
		t.Fatal("runner called")
	}
}

func TestAssessNoEpicBusy(t *testing.T) {
	blocked := make(chan struct{}, 1)
	fr := &fakeRunner{fn: func(ctx context.Context, req claude.Request, on func(claude.Event)) (claude.Result, error) {
		select {
		case blocked <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return claude.Result{}, ctx.Err()
	}}
	e := withRunner(t, fr)
	if err := e.svc.AssessNoEpic([]string{"PAY-17"}); err != nil {
		t.Fatal(err)
	}
	<-blocked
	if err := e.svc.AssessNoEpic([]string{"PAY-18"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second AssessNoEpic = %v", err)
	}
	if err := e.svc.AssessIssue("PAY-18"); !errors.Is(err, ErrBusy) {
		t.Fatalf("AssessIssue = %v", err)
	}
	e.svc.CancelAssess()
	waitIdle(t, e)
}

func TestAssessAllSkipsNoEpic(t *testing.T) {
	e := withRunner(t, &fakeRunner{})
	if err := e.svc.AssessAll(); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e)
	if a, _ := e.st.Assessments(NoEpicKey); len(a) != 0 {
		t.Fatalf("assessments = %+v", a)
	}
	if p, ok := e.svc.AssessStatus().Epics[NoEpicKey]; ok {
		t.Fatalf("progress for no-epic = %+v", p)
	}
}

func TestAssessEpicRejectsNoEpicKey(t *testing.T) {
	e := withRunner(t, &fakeRunner{})
	if err := e.svc.AssessEpic(NoEpicKey, false); !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.svc.EpicRows(NoEpicKey); !errors.Is(err, ErrValidation) {
		t.Fatalf("EpicRows err = %v", err)
	}
}

func TestAssessNoEpicReportsLoadError(t *testing.T) {
	e := setup(t)
	e.fake.FailJQL = map[string]int{"parent is EMPTY": 400}
	e.open(t)
	e.svc.SetRunner(&fakeRunner{})
	defer e.svc.Close()
	err := e.svc.AssessNoEpic([]string{"PAY-17"})
	if err == nil || !strings.Contains(err.Error(), "tickets with no epic unavailable") || errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
}

func TestStandupRefusesWhileFinishedSideLoads(t *testing.T) {
	fr := standupRunner("Done: X")
	e := setup(t)
	release := gateDone(t, e)
	if err := e.svc.OpenBoard(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	e.waitNoEpic(t)
	e.svc.SetRunner(fr)
	t.Cleanup(e.svc.Close)
	ch, _ := e.hub.Subscribe()
	if err := e.svc.GenerateStandup("PAY-1"); err != nil {
		t.Fatal(err)
	}
	ev := waitEvent(t, ch, "epic.standup")
	if m, _ := ev.Data.(map[string]any); m["error"] != "finished tickets are still loading; try standup again in a moment" {
		t.Fatalf("event = %+v", ev.Data)
	}
	if n := len(fr.requests()); n != 0 {
		t.Fatalf("runner called %d times", n)
	}
	release()
	e.waitDone(t)
	if err := e.svc.GenerateStandup("PAY-1"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, ch, "epic.standup")
	if n := len(fr.requests()); n != 1 {
		t.Fatalf("runner called %d times after release", n)
	}
}

func TestAssessUsesLowEffort(t *testing.T) {
	fr := &fakeRunner{}
	e := withRunner(t, fr)
	if err := e.svc.AssessEpic("PAY-3", false); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, "PAY-3", "done")
	var assess, summary bool
	for _, r := range fr.requests() {
		switch string(r.JSONSchema) {
		case assessSchema:
			assess = true
			if r.Effort != "low" {
				t.Errorf("assess effort = %q", r.Effort)
			}
		case summarySchema:
			summary = true
			if r.Effort != "low" {
				t.Errorf("summary effort = %q", r.Effort)
			}
		}
	}
	if !assess || !summary {
		t.Fatalf("assess=%v summary=%v", assess, summary)
	}
}

func TestContentHashIgnoresStatusAndUpdated(t *testing.T) {
	base := jira.Issue{Key: "A-1", Summary: "s", Priority: "High", Size: "M", Status: "To Do"}
	h := contentHash(base)
	moved := base
	moved.Status = "Done"
	moved.Updated = time.Now()
	if contentHash(moved) != h {
		t.Fatal("status/updated changed the hash")
	}
	for name, mod := range map[string]func(*jira.Issue){
		"summary":  func(i *jira.Issue) { i.Summary = "t" },
		"priority": func(i *jira.Issue) { i.Priority = "Low" },
		"size":     func(i *jira.Issue) { i.Size = "L" },
	} {
		c := base
		mod(&c)
		if contentHash(c) == h {
			t.Fatalf("%s change kept the hash", name)
		}
	}
}

func TestContentHashSeesUnsupportedOnlyDescription(t *testing.T) {
	empty := jira.Issue{Key: "A-1", Summary: "s", DescriptionADF: json.RawMessage(`{"type":"doc","version":1,"content":[]}`)}
	media := empty
	media.DescriptionADF = json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"x","type":"file"}}]}]}`)
	if contentHash(empty) == contentHash(media) {
		t.Fatal("image-only and empty descriptions hash the same")
	}
}

func TestAssessmentStale(t *testing.T) {
	now := time.Now()
	is := jira.Issue{Key: "A-1", Summary: "s", Updated: now}
	legacy := store.Assessment{IssueUpdated: now.Add(-time.Hour)}
	if !assessmentStale(legacy, is) {
		t.Fatal("empty hash must fall back to Updated")
	}
	if assessmentStale(store.Assessment{IssueUpdated: now}, is) {
		t.Fatal("legacy fresh row reported stale")
	}
	a := store.Assessment{IssueUpdated: now.Add(-time.Hour), ContentHash: contentHash(is)}
	if assessmentStale(a, is) {
		t.Fatal("matching hash must not be stale despite newer Updated")
	}
	is.Summary = "changed"
	if !assessmentStale(a, is) {
		t.Fatal("changed content must be stale")
	}
}

func TestEpicRowsStaleByContentHash(t *testing.T) {
	e := withRunner(t, &fakeRunner{})
	rows, _ := e.svc.EpicRows("PAY-1")
	for i, r := range rows[:2] {
		h := contentHash(r.Issue)
		if i == 1 {
			h = "different"
		}
		if err := e.st.SaveAssessment(store.Assessment{
			IssueKey: r.Issue.Key, EpicKey: "PAY-1", Verdict: "ready",
			AssessedAt: time.Now(), IssueUpdated: r.Issue.Updated.Add(-time.Hour), ContentHash: h,
		}); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := e.svc.EpicRows("PAY-1")
	if got[0].Stale || !got[1].Stale {
		t.Fatalf("stale = %v %v", got[0].Stale, got[1].Stale)
	}
}
