package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
	"github.com/sergiught/jira-refinery/internal/store"
)

func rowKeys(t *testing.T, e *env, epic string) []string {
	t.Helper()
	var rows []string
	if epic == NoEpicKey {
		r, err := e.svc.NoEpicRows()
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range r {
			rows = append(rows, x.Issue.Key)
		}
		return rows
	}
	r, err := e.svc.EpicRows(epic)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range r {
		rows = append(rows, x.Issue.Key)
	}
	return rows
}

func putCount(e *env) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method == "PUT" {
			n++
		}
	}
	return n
}

func TestAttachMovesTickets(t *testing.T) {
	e := setup(t)
	e.open(t)
	ch, cancel := e.hub.Subscribe()
	defer cancel()
	res, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17", "PAY-18"}, "PAY-1")
	if err != nil || !slices.Equal(res.Added, []string{"PAY-17", "PAY-18"}) {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	e.fake.Lock()
	p17, p18 := e.fake.Issues["PAY-17"].ParentKey, e.fake.Issues["PAY-18"].ParentKey
	e.fake.Unlock()
	if p17 != "PAY-1" || p18 != "PAY-1" {
		t.Fatalf("parents = %q %q", p17, p18)
	}
	ne := rowKeys(t, e, NoEpicKey)
	if slices.Contains(ne, "PAY-17") || slices.Contains(ne, "PAY-18") {
		t.Fatalf("noepic = %v", ne)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	n := 0
	for _, r := range rows {
		if r.Issue.Key == "PAY-17" || r.Issue.Key == "PAY-18" {
			n++
			if r.Issue.ParentKey != "PAY-1" {
				t.Errorf("%s parent = %q", r.Issue.Key, r.Issue.ParentKey)
			}
		}
	}
	if n != 2 {
		t.Fatalf("rows = %v", rowKeys(t, e, "PAY-1"))
	}
	waitEvent(t, ch, "noepic.changed")
}

// Stage 2 can land between the JIRA update and the cache update, dropping the
// key from the fetched list; the attach must still show it under its epic.
func TestAttachLandsInChildrenWhenStageTwoDropsIt(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() {
		e.fake.NoEpicGate = make(chan struct{})
		e.fake.UpdateGate = make(chan struct{})
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	type result struct {
		res AttachResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1")
		done <- result{res, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.ContainsFunc(e.fake.Requests(), func(r jiratest.RecordedRequest) bool {
		return r.Method == "PUT" && r.Path == "/rest/api/3/issue/PAY-17"
	}) {
		if time.Now().After(deadline) {
			t.Fatal("update request never reached JIRA")
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-17"].ParentKey = "PAY-1" // the index already sees the move
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if slices.Contains(rowKeys(t, e, NoEpicKey), "PAY-17") {
		t.Error("PAY-17 still in noepic")
	}
	e.fake.Mutate(func() {
		close(e.fake.UpdateGate)
		e.fake.UpdateGate = nil
	})
	r := <-done
	if r.err != nil || !slices.Equal(r.res.Added, []string{"PAY-17"}) {
		t.Fatalf("attach = %+v, %v; want PAY-17 added", r.res, r.err)
	}
	n := 0
	for _, k := range rowKeys(t, e, "PAY-1") {
		if k == "PAY-17" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("PAY-17 appears %d times under PAY-1, want 1", n)
	}
}

// If stage 2 already dropped the key and a second refresh is pending, the
// attach must still mark the removal so the second fetch cannot restore it.
func TestAttachMarksRemovalWhenAlreadyDroppedByStageTwo(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Mutate(func() {
		e.fake.NoEpicGate = make(chan struct{})
		e.fake.UpdateGate = make(chan struct{})
	})
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	type result struct {
		res AttachResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1")
		done <- result{res, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.ContainsFunc(e.fake.Requests(), func(r jiratest.RecordedRequest) bool {
		return r.Method == "PUT" && r.Path == "/rest/api/3/issue/PAY-17"
	}) {
		if time.Now().After(deadline) {
			t.Fatal("update request never reached JIRA")
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-17"].ParentKey = "PAY-1" // the index already sees the move
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	e.fake.Mutate(func() { e.fake.NoEpicGate = make(chan struct{}) })
	if err := e.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.fake.Mutate(func() {
		close(e.fake.UpdateGate)
		e.fake.UpdateGate = nil
	})
	r := <-done
	if r.err != nil || !slices.Equal(r.res.Added, []string{"PAY-17"}) {
		t.Fatalf("attach = %+v, %v; want PAY-17 added", r.res, r.err)
	}
	e.fake.Mutate(func() {
		e.fake.Issues["PAY-17"].ParentKey = "" // the lagging index sees it unparented again
		close(e.fake.NoEpicGate)
		e.fake.NoEpicGate = nil
	})
	e.waitNoEpic(t)
	if slices.Contains(rowKeys(t, e, NoEpicKey), "PAY-17") {
		t.Error("PAY-17 restored to noepic")
	}
	n := 0
	for _, k := range rowKeys(t, e, "PAY-1") {
		if k == "PAY-17" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("PAY-17 appears %d times under PAY-1, want 1", n)
	}
}

func TestAttachMovesAssessment(t *testing.T) {
	e := setup(t)
	e.open(t)
	if err := e.st.SaveAssessment(store.Assessment{IssueKey: "PAY-17", EpicKey: NoEpicKey, Verdict: "ready"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1"); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.svc.EpicRows("PAY-1")
	for _, r := range rows {
		if r.Issue.Key == "PAY-17" {
			if r.Assessment == nil {
				t.Fatal("assessment not moved")
			}
			return
		}
	}
	t.Fatal("PAY-17 row missing")
}

func TestAttachPartialFailure(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.FailUpdate = map[string]int{"PAY-18": 400}
	res, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17", "PAY-18"}, "PAY-1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Added, []string{"PAY-17"}) || !strings.Contains(res.Failed["PAY-18"], "parent not allowed") {
		t.Fatalf("res = %+v", res)
	}
	if !slices.Contains(rowKeys(t, e, NoEpicKey), "PAY-18") {
		t.Fatal("PAY-18 left no-epic list")
	}
}

func TestAttachSkipsTicketThatGainedParent(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.Lock()
	e.fake.Issues["PAY-17"].ParentKey = "PAY-2"
	e.fake.Unlock()
	res, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1")
	if err != nil || res.Dropped["PAY-17"] != "no longer without an epic" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	e.fake.Lock()
	p := e.fake.Issues["PAY-17"].ParentKey
	e.fake.Unlock()
	if p != "PAY-2" || putCount(e) != 0 {
		t.Fatalf("parent = %q, puts = %d", p, putCount(e))
	}
}

func TestAttachTwiceSecondIsNoop(t *testing.T) {
	e := setup(t)
	e.open(t)
	keys := []string{"PAY-17", "PAY-18"}
	if _, err := e.svc.AttachToEpic(context.Background(), keys, "PAY-1"); err != nil {
		t.Fatal(err)
	}
	before := putCount(e)
	res, err := e.svc.AttachToEpic(context.Background(), keys, "PAY-1")
	if err != nil || len(res.Added) != 0 || len(res.Dropped) != 2 || res.Dropped["PAY-17"] != "no longer without an epic" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if putCount(e) != before {
		t.Fatal("extra PUT sent")
	}
}

func TestAttachUnknownEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-999"); !errors.Is(err, ErrValidation) {
		t.Fatalf("err = %v", err)
	}
}

func TestAttachAuthErrorStops(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.FailUpdate = map[string]int{"PAY-17": 401}
	_, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17", "PAY-18"}, "PAY-1")
	if !errors.Is(err, jira.ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
	ne := rowKeys(t, e, NoEpicKey)
	if !slices.Contains(ne, "PAY-17") || !slices.Contains(ne, "PAY-18") {
		t.Fatalf("noepic = %v", ne)
	}
	for _, r := range e.fake.Requests() {
		if r.Method == "PUT" && strings.HasSuffix(r.Path, "/PAY-18") {
			t.Fatal("PUT sent for PAY-18")
		}
	}
}

func TestPushEpicDraftWhileAttachBusy(t *testing.T) {
	e := setup(t)
	e.open(t)
	id := epicDraft(t, e, "PAY-17")
	release, err := e.svc.acquire("attach")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	e.fake.Lock()
	before := len(e.fake.Issues)
	e.fake.Unlock()
	if _, err := e.svc.PushDraft(context.Background(), id); !errors.Is(err, ErrPushInProgress) {
		t.Fatalf("err = %v", err)
	}
	e.fake.Lock()
	after := len(e.fake.Issues)
	e.fake.Unlock()
	if after != before {
		t.Fatal("epic created while attach busy")
	}
}

func epicDraft(t *testing.T, e *env, keys ...string) int64 {
	t.Helper()
	id, err := e.svc.CreateDraft(store.Draft{Summary: "Login hardening", Kind: "epic", TicketKeys: keys})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPushEpicDraftAttaches(t *testing.T) {
	e := setup(t)
	e.open(t)
	id := epicDraft(t, e, "PAY-17", "PAY-18")
	k, err := e.svc.PushDraft(context.Background(), id)
	if err != nil || k == "" {
		t.Fatalf("key = %q, err = %v", k, err)
	}
	eps, _ := e.svc.Epics()
	found := false
	for _, v := range eps {
		found = found || v.Epic.Key == k
	}
	if !found {
		t.Fatal("new epic not in Epics()")
	}
	rows := rowKeys(t, e, k)
	if !slices.Contains(rows, "PAY-17") || !slices.Contains(rows, "PAY-18") {
		t.Fatalf("rows = %v", rows)
	}
	if d, _ := e.st.Draft(id); d != nil {
		t.Fatal("draft not deleted")
	}
}

func TestPushEpicDraftAttachesWhenRefetchFails(t *testing.T) {
	e := setup(t)
	e.open(t)
	id := epicDraft(t, e, "PAY-17")
	next := 0
	for k := range e.fake.Issues {
		var n int
		if _, err := fmt.Sscanf(k, "PAY-%d", &n); err == nil && n > next {
			next = n
		}
	}
	epic := fmt.Sprintf("PAY-%d", next+1)
	e.fake.FailGet = map[string]int{epic: 500}
	k, err := e.svc.PushDraft(context.Background(), id)
	if k != epic {
		t.Fatalf("key = %q, want %q", k, epic)
	}
	if err == nil {
		t.Fatal("want refetch warning")
	}
	if got := e.fake.Issues["PAY-17"].ParentKey; got != epic {
		t.Fatalf("PAY-17 parent = %q", got)
	}
	if !slices.Contains(rowKeys(t, e, epic), "PAY-17") {
		t.Fatal("PAY-17 not under new epic")
	}
}

func TestPushEpicDraftDropsStaleKeys(t *testing.T) {
	e := setup(t)
	e.open(t)
	if _, err := e.svc.AttachToEpic(context.Background(), []string{"PAY-17"}, "PAY-1"); err != nil {
		t.Fatal(err)
	}
	id := epicDraft(t, e, "PAY-23", "PAY-17")
	k, err := e.svc.PushDraft(context.Background(), id)
	var ae *AttachError
	if !errors.As(err, &ae) || k == "" {
		t.Fatalf("key = %q, err = %v", k, err)
	}
	if len(ae.Result.Dropped) != 2 {
		t.Fatalf("dropped = %v", ae.Result.Dropped)
	}
	e.fake.Lock()
	_, ok := e.fake.Issues[k]
	e.fake.Unlock()
	if !ok {
		t.Fatal("epic missing")
	}
	if d, _ := e.st.Draft(id); d != nil {
		t.Fatal("draft not deleted")
	}
}

func TestPushEpicDraftAttachFailureKeepsEpic(t *testing.T) {
	e := setup(t)
	e.open(t)
	e.fake.FailUpdate = map[string]int{"PAY-18": 400}
	id := epicDraft(t, e, "PAY-17", "PAY-18")
	k, err := e.svc.PushDraft(context.Background(), id)
	var ae *AttachError
	if !errors.As(err, &ae) || ae.Error() != "1 of 2 added" {
		t.Fatalf("err = %v", err)
	}
	e.fake.Lock()
	_, ok := e.fake.Issues[k]
	e.fake.Unlock()
	if !ok {
		t.Fatal("epic missing in fake")
	}
	eps, _ := e.svc.Epics()
	found := false
	for _, v := range eps {
		found = found || v.Epic.Key == k
	}
	if !found {
		t.Fatal("epic not in Epics()")
	}
}
