package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/store"
)

func splitJSON(pieces ...map[string]string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"pieces": pieces, "trimmed_description_md": "Trimmed.", "reason": "too big"})
	return b
}

func piece(sum, size string) map[string]string {
	return map[string]string{"summary": sum, "description_md": "> [!info]\n> ## Context\n> c\n\n> [!success]\n> ## Acceptance criteria\n> - ok", "size": size}
}

func splitRunner(out json.RawMessage) *fakeRunner {
	return &fakeRunner{fn: func(context.Context, claude.Request, func(claude.Event)) (claude.Result, error) {
		return claude.Result{Structured: out}, nil
	}}
}

func TestSplitTicketOK(t *testing.T) {
	fr := splitRunner(splitJSON(piece("A", "S"), piece("B", "M"), piece("C", "L")))
	e := withRunner(t, fr)
	p, err := e.svc.SplitTicket(context.Background(), "PAY-12")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Pieces) != 3 || p.TrimmedDescriptionMD != "Trimmed." || p.Reason != "too big" {
		t.Fatalf("%+v", p)
	}
	reqs := fr.requests()
	if len(reqs) != 1 {
		t.Fatalf("reqs %d", len(reqs))
	}
	r := reqs[0]
	if r.Mode != claude.ModeStructured || string(r.JSONSchema) != splitSchema || r.AppendSystem != SplitSystemPrompt {
		t.Fatalf("request %+v", r)
	}
	if !strings.Contains(r.Prompt, "Daily payout CSV export") || !strings.Contains(r.Prompt, "Finance reconciles by hand.") {
		t.Fatalf("prompt %q", r.Prompt)
	}
}

func TestSplitNoEpicTicket(t *testing.T) {
	e := withRunner(t, splitRunner(splitJSON(piece("A", "S"), piece("B", "M"))))
	p, err := e.svc.SplitTicket(context.Background(), "PAY-17")
	if err != nil || len(p.Pieces) != 2 {
		t.Fatalf("p = %+v, err = %v", p, err)
	}
}

func TestSplitTicketParentNotOnBoard(t *testing.T) {
	e := withRunner(t, splitRunner(splitJSON(piece("A", "S"), piece("B", "M"))))
	e.svc.mu.Lock()
	e.svc.c.epics = nil
	e.svc.mu.Unlock()
	_, err := e.svc.SplitTicket(context.Background(), "PAY-12")
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "ticket's parent epic not on board") {
		t.Fatalf("err = %v", err)
	}
}

func TestSplitTicketBadOutput(t *testing.T) {
	for name, out := range map[string]json.RawMessage{
		"one piece":     splitJSON(piece("A", "S")),
		"six pieces":    splitJSON(piece("A", ""), piece("B", ""), piece("C", ""), piece("D", ""), piece("E", ""), piece("F", "")),
		"empty summary": splitJSON(piece("A", "S"), piece("  ", "S")),
		"empty desc":    json.RawMessage(`{"pieces":[{"summary":"a","description_md":"  ","size":""},{"summary":"b","description_md":"x","size":""}],"trimmed_description_md":"t","reason":"r"}`),
		"empty trim":    json.RawMessage(`{"pieces":[{"summary":"a","description_md":"x","size":""},{"summary":"b","description_md":"x","size":""}],"trimmed_description_md":" ","reason":"r"}`),
	} {
		e := withRunner(t, splitRunner(out))
		_, err := e.svc.SplitTicket(context.Background(), "PAY-12")
		if err == nil || err.Error() != "Claude returned an unusable split" {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestSplitBadSizeBlanked(t *testing.T) {
	e := withRunner(t, splitRunner(splitJSON(piece("A", "HUGE"), piece("B", "M"))))
	p, err := e.svc.SplitTicket(context.Background(), "PAY-12")
	if err != nil {
		t.Fatal(err)
	}
	if p.Pieces[0].Size != "" || p.Pieces[1].Size != "M" {
		t.Fatalf("%+v", p.Pieces)
	}
}

func TestSplitTicketBusy(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	fr := &fakeRunner{fn: func(ctx context.Context, _ claude.Request, _ func(claude.Event)) (claude.Result, error) {
		once.Do(func() { close(started) })
		<-release
		return claude.Result{Structured: splitJSON(piece("A", ""), piece("B", ""))}, nil
	}}
	e := withRunner(t, fr)
	done := make(chan error, 1)
	go func() { _, err := e.svc.SplitTicket(context.Background(), "PAY-12"); done <- err }()
	<-started
	if _, err := e.svc.SplitTicket(context.Background(), "PAY-12"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SplitTicket(context.Background(), "PAY-12"); err != nil {
		t.Fatalf("after release: %v", err)
	}
}

func TestSplitTicketCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fr := &fakeRunner{fn: func(ctx context.Context, _ claude.Request, _ func(claude.Event)) (claude.Result, error) {
		cancel()
		<-ctx.Done()
		return claude.Result{}, ctx.Err()
	}}
	e := withRunner(t, fr)
	if _, err := e.svc.SplitTicket(ctx, "PAY-12"); err == nil {
		t.Fatal("want error")
	}
	if ds, _ := e.st.Drafts(); len(ds) != 0 {
		t.Fatalf("drafts %v", ds)
	}
	if ed, _ := e.st.Edit("PAY-12"); ed != nil {
		t.Fatalf("edit %v", ed)
	}
}

func TestProposeDescriptionMerges(t *testing.T) {
	e := setup(t)
	e.open(t)
	ctx := context.Background()
	if err := e.svc.ProposeEdit(ctx, "PAY-12", store.EditFields{Summary: str("Renamed")}, true); err != nil {
		t.Fatal(err)
	}
	before, _ := e.st.Edit("PAY-12")
	if err := e.svc.ProposeDescription(ctx, "PAY-12", "Shorter."); err != nil {
		t.Fatal(err)
	}
	after, _ := e.st.Edit("PAY-12")
	if after.Proposed.Summary == nil || *after.Proposed.Summary != "Renamed" || after.Proposed.DescriptionMD == nil || *after.Proposed.DescriptionMD != "Shorter." {
		t.Fatalf("%+v", after.Proposed)
	}
	if !after.BaseUpdated.Equal(before.BaseUpdated) || *after.Base.Summary != *before.Base.Summary {
		t.Fatalf("base changed: %+v vs %+v", after, before)
	}
}

func TestSplitRejectsEpicIssue(t *testing.T) {
	e := withRunner(t, splitRunner(splitJSON(piece("A", "S"), piece("B", "M"))))
	_, err := e.svc.SplitTicket(context.Background(), "PAY-1")
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "ticket has no parent epic") {
		t.Fatalf("err = %v", err)
	}
}
