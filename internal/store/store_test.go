package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func sp(s string) *string { return &s }

func TestAssessmentUpsert(t *testing.T) {
	s := open(t)
	now := time.Now().UTC()
	a := Assessment{IssueKey: "A-1", EpicKey: "E-1", Verdict: "bad", Reason: "r1", Missing: []string{"x", "y"}, AssessedAt: now, IssueUpdated: now}
	if err := s.SaveAssessment(a); err != nil {
		t.Fatal(err)
	}
	a.Verdict, a.Reason = "good", "r2"
	if err := s.SaveAssessment(a); err != nil {
		t.Fatal(err)
	}
	m, err := s.Assessments("E-1")
	if err != nil || len(m) != 1 {
		t.Fatalf("m=%v err=%v", m, err)
	}
	got := m["A-1"]
	if got.Verdict != "good" || got.Reason != "r2" || !reflect.DeepEqual(got.Missing, []string{"x", "y"}) {
		t.Fatalf("got %+v", got)
	}
	if !got.AssessedAt.Equal(now) || !got.IssueUpdated.Equal(now) {
		t.Fatalf("times %v %v", got.AssessedAt, got.IssueUpdated)
	}
	// nil Missing comes back as an empty, non-nil slice
	a.IssueKey, a.Missing = "A-2", nil
	if err := s.SaveAssessment(a); err != nil {
		t.Fatal(err)
	}
	m, _ = s.Assessments("E-1")
	if m["A-2"].Missing == nil || len(m["A-2"].Missing) != 0 {
		t.Fatalf("Missing = %#v", m["A-2"].Missing)
	}
}

func TestEpicSummaryNone(t *testing.T) {
	s := open(t)
	got, err := s.EpicSummary("E-1")
	if got != nil || err != nil {
		t.Fatalf("%v %v", got, err)
	}
	now := time.Now().UTC()
	if err := s.SaveEpicSummary(EpicSummary{EpicKey: "E-1", Summary: "one", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEpicSummary(EpicSummary{EpicKey: "E-1", Summary: "two", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.EpicSummary("E-1")
	if got == nil || got.Summary != "two" {
		t.Fatalf("%+v", got)
	}
}

func TestDraftCRUD(t *testing.T) {
	s := open(t)
	t0 := time.Now().UTC()
	id1, err := s.CreateDraft(Draft{EpicKey: "E", IssueTypeID: "1", Summary: "s1", DescriptionMD: "d", Priority: "High", Size: "M", CreatedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	id2, _ := s.CreateDraft(Draft{EpicKey: "E", Summary: "s2", CreatedAt: t0.Add(time.Second)})
	if id1 == id2 {
		t.Fatal("ids equal")
	}
	d, _ := s.Draft(id1)
	if d == nil || d.Summary != "s1" || d.Size != "M" || d.ID != id1 {
		t.Fatalf("%+v", d)
	}
	d.Summary = "changed"
	if err := s.UpdateDraft(*d); err != nil {
		t.Fatal(err)
	}
	d, _ = s.Draft(id1)
	if d.Summary != "changed" {
		t.Fatal("not updated")
	}
	list, _ := s.Drafts()
	if len(list) != 2 || list[0].ID != id1 || list[1].ID != id2 {
		t.Fatalf("%+v", list)
	}
	if err := s.DeleteDraft(id1); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Draft(id1); d != nil || err != nil {
		t.Fatalf("%v %v", d, err)
	}
	if err := s.DeleteDraft(id1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	if err := s.UpdateDraft(Draft{ID: 999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
}

func TestEditReplaces(t *testing.T) {
	s := open(t)
	now := time.Now().UTC()
	base := EditFields{Summary: sp("a"), DescriptionMD: sp("b"), Priority: sp("c"), Size: sp("")}
	if err := s.SaveEdit(ProposedEdit{IssueKey: "A-1", Proposed: EditFields{Summary: sp("first")}, Base: base, BaseUpdated: now, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEdit(ProposedEdit{IssueKey: "A-1", Proposed: EditFields{Priority: sp("")}, Base: base, BaseUpdated: now, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	e, err := s.Edit("A-1")
	if err != nil || e == nil {
		t.Fatalf("%v %v", e, err)
	}
	if e.Proposed.Summary != nil || e.Proposed.DescriptionMD != nil || e.Proposed.Size != nil {
		t.Fatalf("nil fields not nil: %+v", e.Proposed)
	}
	if e.Proposed.Priority == nil || *e.Proposed.Priority != "" {
		t.Fatalf("empty ptr lost: %+v", e.Proposed)
	}
	if e.Base.Size == nil || *e.Base.Summary != "a" || !e.BaseUpdated.Equal(now) {
		t.Fatalf("%+v", e)
	}
	if err := s.DeleteEdit("A-1"); err != nil {
		t.Fatal(err)
	}
	if e, err := s.Edit("A-1"); e != nil || err != nil {
		t.Fatalf("%v %v", e, err)
	}
}

func TestSessionScopedByFolder(t *testing.T) {
	s := open(t)
	if err := s.SetSession("/a", "sel", "id-a"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSession("/b", "sel", "id-b"); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Session("/a", "sel")
	b, _ := s.Session("/b", "sel")
	if a != "id-a" || b != "id-b" {
		t.Fatalf("%q %q", a, b)
	}
	if err := s.SetSession("/a", "sel", "id-a2"); err != nil {
		t.Fatal(err)
	}
	if a, _ = s.Session("/a", "sel"); a != "id-a2" {
		t.Fatal(a)
	}
	if err := s.DeleteSession("/a", "sel"); err != nil {
		t.Fatal(err)
	}
	if a, _ = s.Session("/a", "sel"); a != "" {
		t.Fatal(a)
	}
	if b, _ = s.Session("/b", "sel"); b != "id-b" {
		t.Fatal(b)
	}
}

func TestKV(t *testing.T) {
	s := open(t)
	if v, err := s.Get("k"); v != "" || err != nil {
		t.Fatalf("%q %v", v, err)
	}
	if err := s.Set("k", "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("k", "2"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Get("k"); v != "2" {
		t.Fatal(v)
	}
}

func TestOpenTwice(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.db")
	s1, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s1.Close() }()
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if err := s1.Set("k", "v"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s2.Get("k"); v != "v" {
		t.Fatal(v)
	}
}

func TestFileModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	p := filepath.Join(dir, "state.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", fi, err)
	}
	di, _ := os.Stat(dir)
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir: %v", di.Mode())
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/x/data")
	p, err := DefaultPath()
	if err != nil || p != "/x/data/refinery/state.db" {
		t.Fatalf("%q %v", p, err)
	}
}

func TestBoardFolders(t *testing.T) {
	s := open(t)
	got, err := s.BoardFolders(1)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, p := range []string{"/b", "/a", "/b"} {
		if err := s.AddBoardFolder(1, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddBoardFolder(2, "/other"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.BoardFolders(1)
	if !reflect.DeepEqual(got, []string{"/b", "/a"}) {
		t.Fatalf("got %v", got)
	}
	if err := s.RemoveBoardFolder(1, "/b"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.BoardFolders(1)
	if !reflect.DeepEqual(got, []string{"/a"}) {
		t.Fatalf("after remove: %v", got)
	}
	if g, _ := s.BoardFolders(2); len(g) != 1 {
		t.Fatalf("board 2: %v", g)
	}
}

func TestChatFolders(t *testing.T) {
	s := open(t)
	for _, p := range []string{"/b", "/a", "/b"} {
		if err := s.AddChatFolder("EPIC-1", p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddChatFolder("", "/none"); err != nil {
		t.Fatal(err)
	}
	got, err := s.ChatFolders("EPIC-1")
	if err != nil || !reflect.DeepEqual(got, []string{"/b", "/a"}) {
		t.Fatalf("got %v %v", got, err)
	}
	if err := s.ClearChatFolders("EPIC-1"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.ChatFolders("EPIC-1"); len(got) != 0 {
		t.Fatalf("after clear: %v", got)
	}
	if got, _ = s.ChatFolders(""); len(got) != 1 {
		t.Fatalf("other selection: %v", got)
	}
}
