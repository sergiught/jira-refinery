package store

import (
	"database/sql"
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

func TestDraftRoundTripNewFields(t *testing.T) {
	s := open(t)
	t0 := time.Now().UTC()
	id, err := s.CreateDraft(Draft{ProjectKey: "PAY", Kind: "epic", Summary: "e", TicketKeys: []string{"PAY-17", "PAY-18"}, CreatedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PAY-17", "PAY-18"}
	d, _ := s.Draft(id)
	if d == nil || d.EpicKey != "" || d.ProjectKey != "PAY" || d.Kind != "epic" || !reflect.DeepEqual(d.TicketKeys, want) {
		t.Fatalf("%+v", d)
	}
	list, _ := s.Drafts()
	if len(list) != 1 || !reflect.DeepEqual(list[0], *d) {
		t.Fatalf("%+v", list)
	}
	d.TicketKeys = []string{"PAY-17"}
	if err := s.UpdateDraft(*d); err != nil {
		t.Fatal(err)
	}
	d, _ = s.Draft(id)
	if !reflect.DeepEqual(d.TicketKeys, []string{"PAY-17"}) {
		t.Fatalf("%+v", d)
	}
}

func TestDraftNilTicketKeys(t *testing.T) {
	s := open(t)
	id, err := s.CreateDraft(Draft{EpicKey: "E", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := s.Draft(id)
	if d == nil || len(d.TicketKeys) != 0 {
		t.Fatalf("%+v", d)
	}
}

const schemaV1 = `
CREATE TABLE IF NOT EXISTS assessments (
  issue_key TEXT PRIMARY KEY,
  epic_key TEXT NOT NULL,
  verdict TEXT NOT NULL,
  reason TEXT NOT NULL,
  missing TEXT NOT NULL,
  assessed_at TEXT NOT NULL,
  issue_updated TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_assessments_epic ON assessments(epic_key);
CREATE TABLE IF NOT EXISTS epic_summaries (
  epic_key TEXT PRIMARY KEY,
  summary TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS drafts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  epic_key TEXT NOT NULL,
  issue_type_id TEXT NOT NULL,
  summary TEXT NOT NULL,
  description_md TEXT NOT NULL,
  priority TEXT NOT NULL,
  size TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS edits (
  issue_key TEXT PRIMARY KEY,
  proposed TEXT NOT NULL,
  base TEXT NOT NULL,
  base_updated TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
  folder TEXT NOT NULL,
  selection TEXT NOT NULL,
  session_id TEXT NOT NULL,
  PRIMARY KEY (folder, selection)
);
CREATE TABLE IF NOT EXISTS kv (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS board_folders (
  board_id INTEGER NOT NULL,
  path TEXT NOT NULL,
  added_at TEXT NOT NULL,
  PRIMARY KEY (board_id, path)
);
CREATE TABLE IF NOT EXISTS chat_folders (
  selection TEXT NOT NULL,
  path TEXT NOT NULL,
  added_at TEXT NOT NULL,
  PRIMARY KEY (selection, path)
);
CREATE TABLE IF NOT EXISTS epic_standups(epic_key TEXT PRIMARY KEY, text TEXT NOT NULL, created_at TEXT NOT NULL);
PRAGMA user_version = 1;
`

func TestMigrateV1Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO drafts(epic_key,issue_type_id,summary,description_md,priority,size,created_at) VALUES('E','1','old','d','High','M',?)`, ts(time.Now())); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	for i := 0; i < 2; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		list, err := s.Drafts()
		if err != nil || len(list) != 1 {
			t.Fatalf("%v %+v", err, list)
		}
		if d := list[0]; d.Summary != "old" || d.ProjectKey != "" || d.Kind != "" || len(d.TicketKeys) != 0 {
			t.Fatalf("%+v", d)
		}
		var v int
		if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != 3 {
			t.Fatalf("version %d %v", v, err)
		}
		_ = s.Close()
	}
}

func TestMoveAssessment(t *testing.T) {
	s := open(t)
	now := time.Now().UTC()
	if err := s.SaveAssessment(Assessment{IssueKey: "PAY-5", EpicKey: "_noepic", Verdict: "ready", AssessedAt: now, IssueUpdated: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveAssessment("PAY-5", "PAY-1"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Assessments("PAY-1"); len(m) != 1 || m["PAY-5"].IssueKey != "PAY-5" {
		t.Fatalf("%+v", m)
	}
	if m, _ := s.Assessments("_noepic"); len(m) != 0 {
		t.Fatalf("%+v", m)
	}
	if err := s.MoveAssessment("NOPE-1", "PAY-1"); err != nil {
		t.Fatalf("missing: %v", err)
	}
}

func TestSuggestionsPerBoard(t *testing.T) {
	s := open(t)
	t0 := time.Now().UTC()
	two := []Suggestion{
		{Kind: "existing", EpicKey: "PAY-1", Reason: "r1", Items: []SuggestionItem{{Key: "PAY-5", Reason: "x"}}, CreatedAt: t0},
		{Kind: "new", Title: "T", DescriptionMD: "d", Reason: "r2", Items: []SuggestionItem{{Key: "PAY-6", Reason: "y"}, {Key: "PAY-7", Reason: "z"}}, CreatedAt: t0.Add(time.Second)},
	}
	if err := s.AddSuggestions(1, two); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSuggestions(2, []Suggestion{{Kind: "new", Title: "O", Items: nil, CreatedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Suggestions(1)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %+v", err, got)
	}
	if got[0].EpicKey != "PAY-1" || got[1].Title != "T" || got[0].BoardID != 1 || got[0].ID == 0 ||
		!reflect.DeepEqual(got[1].Items, two[1].Items) || !reflect.DeepEqual(got[0].Items, two[0].Items) {
		t.Fatalf("%+v", got)
	}
	if err := s.DeleteSuggestion(1, got[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSuggestion(2, got[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong board: %v", err)
	}
	if g, _ := s.Suggestions(1); len(g) != 1 {
		t.Fatalf("%+v", g)
	}
	if err := s.ClearSuggestions(1); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Suggestions(1); len(g) != 0 {
		t.Fatalf("%+v", g)
	}
	if g, _ := s.Suggestions(2); len(g) != 1 {
		t.Fatalf("%+v", g)
	}
}

func TestInsertEditRefusesExisting(t *testing.T) {
	s := open(t)
	now := time.Now().UTC()
	e := ProposedEdit{IssueKey: "A-1", Proposed: EditFields{Summary: sp("first")}, BaseUpdated: now, CreatedAt: now}
	if err := s.SaveEdit(e); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertEdit(e); !errors.Is(err, ErrEditExists) {
		t.Fatalf("err=%v", err)
	}
	e.IssueKey = "A-2"
	if err := s.InsertEdit(e); err != nil {
		t.Fatal(err)
	}
	got, err := s.Edit("A-2")
	if err != nil || got == nil || got.Proposed.Summary == nil || *got.Proposed.Summary != "first" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestEditKeys(t *testing.T) {
	s := open(t)
	keys, err := s.EditKeys()
	if err != nil || keys == nil || len(keys) != 0 {
		t.Fatalf("%v %v", keys, err)
	}
	now := time.Now().UTC()
	for _, k := range []string{"A-1", "A-2"} {
		if err := s.SaveEdit(ProposedEdit{IssueKey: k, Proposed: EditFields{Summary: sp("x")}, BaseUpdated: now, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	keys, err = s.EditKeys()
	if err != nil || len(keys) != 2 || !keys["A-1"] || !keys["A-2"] {
		t.Fatalf("%v %v", keys, err)
	}
}

func TestMigrateV3AddsContentHash(t *testing.T) {
	for _, from := range []int{1, 2} {
		path := filepath.Join(t.TempDir(), "state.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(schemaV1); err != nil {
			t.Fatal(err)
		}
		if from == 2 {
			if _, err := db.Exec(schemaV2); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec(`INSERT INTO assessments(issue_key,epic_key,verdict,reason,missing,assessed_at,issue_updated) VALUES('A-1','E','ready','r','[]',?,?)`, ts(time.Now()), ts(time.Now())); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()

		s, err := Open(path)
		if err != nil {
			t.Fatalf("from v%d: %v", from, err)
		}
		var v int
		if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != 3 {
			t.Fatalf("from v%d: version %d %v", from, v, err)
		}
		got, err := s.Assessments("E")
		if err != nil || got["A-1"].ContentHash != "" {
			t.Fatalf("from v%d: %v %+v", from, err, got)
		}
		if err := s.SaveAssessment(Assessment{IssueKey: "A-1", EpicKey: "E", Verdict: "ready", AssessedAt: time.Now(), IssueUpdated: time.Now(), ContentHash: "abc"}); err != nil {
			t.Fatal(err)
		}
		got, err = s.Assessments("E")
		if err != nil || got["A-1"].ContentHash != "abc" {
			t.Fatalf("from v%d: %v %+v", from, err, got)
		}
		if err := s.SaveEpicSummary(EpicSummary{EpicKey: "E", Summary: "x", CreatedAt: time.Now(), InputHash: "h1"}); err != nil {
			t.Fatal(err)
		}
		if es, err := s.EpicSummary("E"); err != nil || es == nil || es.InputHash != "h1" {
			t.Fatalf("from v%d: input hash %v %+v", from, err, es)
		}
		_ = s.Close()
	}
}
