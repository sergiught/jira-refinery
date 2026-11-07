package jira

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sergiught/jira-refinery/internal/jira/jiratest"
)

func historyFixture(t *testing.T) (*Client, *jiratest.Fake, []Issue, time.Time) {
	t.Helper()
	c, fake, _ := setup(t)
	base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	fake.Mutate(func() {
		fake.Issues["PAY-1"] = &jiratest.FakeIssue{
			Key: "PAY-1", ID: "10001", ProjectKey: "PAY", Status: "Done", StatusCategory: "done", Created: base,
			History: []jiratest.FakeStatusChange{
				{At: base.Add(48 * time.Hour), From: "In Progress", To: "Done"},
				{At: base.Add(24 * time.Hour), From: "To Do", To: "In Progress"},
				{At: base.Add(72 * time.Hour), From: "Done", To: "Reopened"},
			},
		}
		fake.Issues["PAY-2"] = &jiratest.FakeIssue{Key: "PAY-2", ID: "10002", ProjectKey: "PAY", Created: base}
	})
	issues := []Issue{{ID: "10001", Key: "PAY-1"}, {ID: "10002", Key: "PAY-2"}}
	return c, fake, issues, base
}

func checkHistory(t *testing.T, got map[string][]StatusChange, base time.Time) {
	t.Helper()
	h := got["PAY-1"]
	if len(got) != 1 || len(h) != 3 {
		t.Fatalf("history = %+v", got)
	}
	want := []StatusChange{
		{At: base.Add(24 * time.Hour), From: "To Do", To: "In Progress"},
		{At: base.Add(48 * time.Hour), From: "In Progress", To: "Done"},
		{At: base.Add(72 * time.Hour), From: "Done", To: "Reopened"},
	}
	for i, w := range want {
		if !h[i].At.Equal(w.At) || h[i].From != w.From || h[i].To != w.To {
			t.Fatalf("change %d = %+v, want %+v", i, h[i], w)
		}
	}
}

func TestStatusHistoryBulk(t *testing.T) {
	c, fake, issues, base := historyFixture(t)
	got, err := c.StatusHistory(context.Background(), issues)
	if err != nil {
		t.Fatal(err)
	}
	checkHistory(t, got, base)
	n := 0
	for _, r := range fake.Requests() {
		if r.Path == "/rest/api/3/changelog/bulkfetch" {
			n++
			var body struct {
				FieldIDs []string `json:"fieldIds"`
				IDs      []string `json:"issueIdsOrKeys"`
			}
			if err := json.Unmarshal(r.Body, &body); err != nil {
				t.Fatal(err)
			}
			if len(body.FieldIDs) != 1 || body.FieldIDs[0] != "status" || len(body.IDs) != 2 || body.IDs[0] != "10001" {
				t.Fatalf("body = %s", r.Body)
			}
		}
	}
	if n != 1 {
		t.Fatalf("bulkfetch requests = %d", n)
	}
}

func TestStatusHistoryBulkPaging(t *testing.T) {
	c, fake, issues, base := historyFixture(t)
	fake.Mutate(func() {
		fake.BulkPageSize = 2
		fake.Issues["PAY-2"].History = []jiratest.FakeStatusChange{{At: base.Add(time.Hour), From: "To Do", To: "In Progress"}}
	})
	got, err := c.StatusHistory(context.Background(), issues)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["PAY-1"]) != 3 || len(got["PAY-2"]) != 1 {
		t.Fatalf("history = %+v", got)
	}
}

func TestStatusHistoryCreatedEpochMillis(t *testing.T) {
	c, fake, issues, base := historyFixture(t)
	fake.Mutate(func() { fake.BulkEpochMillis = true })
	got, err := c.StatusHistory(context.Background(), issues)
	if err != nil {
		t.Fatal(err)
	}
	checkHistory(t, got, base)
}

func TestStatusHistoryFallback(t *testing.T) {
	c, fake, issues, base := historyFixture(t)
	fake.FailBulkChangelog(404)
	fake.Mutate(func() { fake.ChangelogPageSize = 2 })
	got, err := c.StatusHistory(context.Background(), issues)
	if err != nil {
		t.Fatal(err)
	}
	checkHistory(t, got, base)
	pages := 0
	for _, r := range fake.Requests() {
		if r.Method == "GET" && r.Path == "/rest/api/3/issue/PAY-1/changelog" {
			pages++
		}
	}
	if pages != 2 {
		t.Fatalf("PAY-1 changelog pages = %d", pages)
	}
}

func TestStatusHistoryEmptyInput(t *testing.T) {
	c, fake, _ := setup(t)
	got, err := c.StatusHistory(context.Background(), nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("requests = %d", n)
	}
}
