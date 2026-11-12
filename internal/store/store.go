// Package store keeps local state (assessments, drafts, edits, sessions) in SQLite.
package store

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"

	"github.com/sergiught/jira-refinery/internal/appdir"
)

//go:embed schema.sql
var schema string

// ErrNotFound is returned (wrapped) when a row to update or delete is missing.
var ErrNotFound = errors.New("store: not found")

// SQLite extended result codes for constraint failures.
const (
	sqliteConstraintPrimaryKey = 1555
	sqliteConstraintUnique     = 2067
)

// ErrEditExists is returned by InsertEdit when a pending edit already exists for the issue.
var ErrEditExists = errors.New("edit already exists")

type Assessment struct {
	IssueKey, EpicKey, Verdict, Reason string
	Missing                            []string
	AssessedAt, IssueUpdated           time.Time // IssueUpdated = JIRA updated at assessment time
	ContentHash                        string    // hash of the content Claude saw; "" for pre-v3 rows
}

type EpicSummary struct {
	EpicKey, Summary string
	InputHash        string // fingerprint of what the summary was written from; "" pre-fingerprint
	CreatedAt        time.Time
}

type EpicStandup struct {
	EpicKey, Text string
	CreatedAt     time.Time
}

type Draft struct {
	ID                                                           int64
	EpicKey, IssueTypeID, Summary, DescriptionMD, Priority, Size string
	ProjectKey                                                   string   // no-epic drafts only; "" for epic-child drafts
	Kind                                                         string   // "" = ticket, "epic" = epic draft
	TicketKeys                                                   []string // epic drafts only: tickets to attach on push
	CreatedAt                                                    time.Time
}

// EditFields is JSON-encoded in the DB; nil means "unchanged / not set".
type EditFields struct{ Summary, DescriptionMD, Priority, Size *string }

type ProposedEdit struct {
	IssueKey               string
	Proposed               EditFields
	Base                   EditFields // full current values at proposal time (all non-nil)
	BaseUpdated, CreatedAt time.Time
}

type Store struct{ db *sql.DB }

// DefaultPath returns $XDG_DATA_HOME (or ~/.local/share)/refinery/state.db.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	dir, err := appdir.Dir(base)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "state.db"), nil
}

// Open creates the directory (0700) and database file (0600), enables WAL and migrates.
func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()

	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	u := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

const schemaV2 = `
ALTER TABLE drafts ADD COLUMN project_key TEXT NOT NULL DEFAULT '';
ALTER TABLE drafts ADD COLUMN kind TEXT NOT NULL DEFAULT '';
ALTER TABLE drafts ADD COLUMN ticket_keys TEXT NOT NULL DEFAULT '[]';
CREATE TABLE suggestions (id INTEGER PRIMARY KEY AUTOINCREMENT, board_id INTEGER NOT NULL, kind TEXT NOT NULL,
  epic_key TEXT NOT NULL, title TEXT NOT NULL, description_md TEXT NOT NULL, reason TEXT NOT NULL,
  items TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE INDEX idx_suggestions_board ON suggestions(board_id);
PRAGMA user_version = 2;`

const schemaV3 = `
ALTER TABLE assessments ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_summaries ADD COLUMN input_hash TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 3;`

// migrate upgrades a database stepwise (v1 -> v2 -> v3) in one transaction.
func migrate(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v >= 3 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if v < 2 {
		if _, err := tx.Exec(schemaV2); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(schemaV3); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(v string) (time.Time, error) { return time.Parse(time.RFC3339Nano, v) }

func (s *Store) SaveAssessment(a Assessment) error {
	missing := a.Missing
	if missing == nil {
		missing = []string{}
	}
	mj, err := json.Marshal(missing)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO assessments(issue_key,epic_key,verdict,reason,missing,assessed_at,issue_updated,content_hash)
VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(issue_key) DO UPDATE SET epic_key=excluded.epic_key, verdict=excluded.verdict,
 reason=excluded.reason, missing=excluded.missing, assessed_at=excluded.assessed_at, issue_updated=excluded.issue_updated,
 content_hash=excluded.content_hash`,
		a.IssueKey, a.EpicKey, a.Verdict, a.Reason, string(mj), ts(a.AssessedAt), ts(a.IssueUpdated), a.ContentHash)
	return err
}

// Assessments returns the assessments for an epic, keyed by issue key.
func (s *Store) Assessments(epicKey string) (map[string]Assessment, error) {
	rows, err := s.db.Query(`SELECT issue_key,epic_key,verdict,reason,missing,assessed_at,issue_updated,content_hash
FROM assessments WHERE epic_key=?`, epicKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Assessment{}
	for rows.Next() {
		var a Assessment
		var mj, at, iu string
		if err := rows.Scan(&a.IssueKey, &a.EpicKey, &a.Verdict, &a.Reason, &mj, &at, &iu, &a.ContentHash); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(mj), &a.Missing); err != nil {
			return nil, err
		}
		if a.Missing == nil {
			a.Missing = []string{}
		}
		if a.AssessedAt, err = parseTS(at); err != nil {
			return nil, err
		}
		if a.IssueUpdated, err = parseTS(iu); err != nil {
			return nil, err
		}
		out[a.IssueKey] = a
	}
	return out, rows.Err()
}

func (s *Store) SaveEpicSummary(e EpicSummary) error {
	_, err := s.db.Exec(`INSERT INTO epic_summaries(epic_key,summary,created_at,input_hash) VALUES(?,?,?,?)
ON CONFLICT(epic_key) DO UPDATE SET summary=excluded.summary, created_at=excluded.created_at, input_hash=excluded.input_hash`,
		e.EpicKey, e.Summary, ts(e.CreatedAt), e.InputHash)
	return err
}

// EpicSummary returns nil, nil if none exists.
func (s *Store) EpicSummary(epicKey string) (*EpicSummary, error) {
	var e EpicSummary
	var c string
	err := s.db.QueryRow(`SELECT epic_key,summary,created_at,input_hash FROM epic_summaries WHERE epic_key=?`, epicKey).
		Scan(&e.EpicKey, &e.Summary, &c, &e.InputHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if e.CreatedAt, err = parseTS(c); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) SaveStandup(e EpicStandup) error {
	_, err := s.db.Exec(`INSERT INTO epic_standups(epic_key,text,created_at) VALUES(?,?,?)
ON CONFLICT(epic_key) DO UPDATE SET text=excluded.text, created_at=excluded.created_at`,
		e.EpicKey, e.Text, ts(e.CreatedAt))
	return err
}

// Standup returns nil, nil if none exists.
func (s *Store) Standup(epicKey string) (*EpicStandup, error) {
	var e EpicStandup
	var c string
	err := s.db.QueryRow(`SELECT epic_key,text,created_at FROM epic_standups WHERE epic_key=?`, epicKey).
		Scan(&e.EpicKey, &e.Text, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if e.CreatedAt, err = parseTS(c); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) CreateDraft(d Draft) (int64, error) {
	tk, err := json.Marshal(nonNil(d.TicketKeys))
	if err != nil {
		return 0, err
	}
	r, err := s.db.Exec(`INSERT INTO drafts(epic_key,issue_type_id,summary,description_md,priority,size,project_key,kind,ticket_keys,created_at)
VALUES(?,?,?,?,?,?,?,?,?,?)`, d.EpicKey, d.IssueTypeID, d.Summary, d.DescriptionMD, d.Priority, d.Size, d.ProjectKey, d.Kind, string(tk), ts(d.CreatedAt))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func rowsAffected(r sql.Result, what string, id any) error {
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s %v: %w", what, id, ErrNotFound)
	}
	return nil
}

// UpdateDraft updates every field except CreatedAt; a missing id wraps ErrNotFound.
func (s *Store) UpdateDraft(d Draft) error {
	tk, err := json.Marshal(nonNil(d.TicketKeys))
	if err != nil {
		return err
	}
	r, err := s.db.Exec(`UPDATE drafts SET epic_key=?,issue_type_id=?,summary=?,description_md=?,priority=?,size=?,project_key=?,kind=?,ticket_keys=? WHERE id=?`,
		d.EpicKey, d.IssueTypeID, d.Summary, d.DescriptionMD, d.Priority, d.Size, d.ProjectKey, d.Kind, string(tk), d.ID)
	if err != nil {
		return err
	}
	return rowsAffected(r, "draft", d.ID)
}

func (s *Store) DeleteDraft(id int64) error {
	r, err := s.db.Exec(`DELETE FROM drafts WHERE id=?`, id)
	if err != nil {
		return err
	}
	return rowsAffected(r, "draft", id)
}

const draftCols = `id,epic_key,issue_type_id,summary,description_md,priority,size,project_key,kind,ticket_keys,created_at`

type scanner interface{ Scan(...any) error }

func scanDraft(r scanner) (Draft, error) {
	var d Draft
	var c, tk string
	if err := r.Scan(&d.ID, &d.EpicKey, &d.IssueTypeID, &d.Summary, &d.DescriptionMD, &d.Priority, &d.Size, &d.ProjectKey, &d.Kind, &tk, &c); err != nil {
		return d, err
	}
	if err := json.Unmarshal([]byte(tk), &d.TicketKeys); err != nil {
		return d, err
	}
	var err error
	d.CreatedAt, err = parseTS(c)
	return d, err
}

// Draft returns nil, nil if the id does not exist.
func (s *Store) Draft(id int64) (*Draft, error) {
	d, err := scanDraft(s.db.QueryRow(`SELECT `+draftCols+` FROM drafts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// Drafts returns all drafts, oldest first.
func (s *Store) Drafts() ([]Draft, error) {
	rows, err := s.db.Query(`SELECT ` + draftCols + ` FROM drafts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Draft
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SaveEdit(e ProposedEdit) error {
	pj, err := json.Marshal(e.Proposed)
	if err != nil {
		return err
	}
	bj, err := json.Marshal(e.Base)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO edits(issue_key,proposed,base,base_updated,created_at) VALUES(?,?,?,?,?)
ON CONFLICT(issue_key) DO UPDATE SET proposed=excluded.proposed, base=excluded.base,
 base_updated=excluded.base_updated, created_at=excluded.created_at`,
		e.IssueKey, string(pj), string(bj), ts(e.BaseUpdated), ts(e.CreatedAt))
	return err
}

// InsertEdit stores e only if no edit exists for its issue; otherwise it returns ErrEditExists.
func (s *Store) InsertEdit(e ProposedEdit) error {
	pj, err := json.Marshal(e.Proposed)
	if err != nil {
		return err
	}
	bj, err := json.Marshal(e.Base)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO edits(issue_key,proposed,base,base_updated,created_at) VALUES(?,?,?,?,?)`,
		e.IssueKey, string(pj), string(bj), ts(e.BaseUpdated), ts(e.CreatedAt))
	var se *sqlite.Error
	if errors.As(err, &se) && (se.Code() == sqliteConstraintUnique || se.Code() == sqliteConstraintPrimaryKey) {
		return ErrEditExists
	}
	return err
}

// EditKeys returns the set of issue keys that have a pending edit.
func (s *Store) EditKeys() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT issue_key FROM edits`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// Edit returns nil, nil if none exists.
func (s *Store) Edit(issueKey string) (*ProposedEdit, error) {
	e := ProposedEdit{IssueKey: issueKey}
	var pj, bj, bu, c string
	err := s.db.QueryRow(`SELECT proposed,base,base_updated,created_at FROM edits WHERE issue_key=?`, issueKey).
		Scan(&pj, &bj, &bu, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(pj), &e.Proposed); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(bj), &e.Base); err != nil {
		return nil, err
	}
	if e.BaseUpdated, err = parseTS(bu); err != nil {
		return nil, err
	}
	if e.CreatedAt, err = parseTS(c); err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) DeleteEdit(issueKey string) error {
	_, err := s.db.Exec(`DELETE FROM edits WHERE issue_key=?`, issueKey)
	return err
}

// Session returns "" if none.
func (s *Store) Session(folder, selection string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT session_id FROM sessions WHERE folder=? AND selection=?`, folder, selection).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Store) SetSession(folder, selection, sessionID string) error {
	_, err := s.db.Exec(`INSERT INTO sessions(folder,selection,session_id) VALUES(?,?,?)
ON CONFLICT(folder,selection) DO UPDATE SET session_id=excluded.session_id`, folder, selection, sessionID)
	return err
}

func (s *Store) DeleteSession(folder, selection string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE folder=? AND selection=?`, folder, selection)
	return err
}

func (s *Store) folders(query string, arg any) ([]string, error) {
	rows, err := s.db.Query(query, arg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BoardFolders returns the code folders saved for a board, oldest first.
func (s *Store) BoardFolders(boardID int) ([]string, error) {
	return s.folders(`SELECT path FROM board_folders WHERE board_id=? ORDER BY added_at, path`, boardID)
}

// AddBoardFolder is idempotent.
func (s *Store) AddBoardFolder(boardID int, path string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO board_folders(board_id,path,added_at) VALUES(?,?,?)`, boardID, path, ts(time.Now()))
	return err
}

func (s *Store) RemoveBoardFolder(boardID int, path string) error {
	_, err := s.db.Exec(`DELETE FROM board_folders WHERE board_id=? AND path=?`, boardID, path)
	return err
}

// ChatFolders returns the code folders named in one conversation, oldest first.
func (s *Store) ChatFolders(selection string) ([]string, error) {
	return s.folders(`SELECT path FROM chat_folders WHERE selection=? ORDER BY added_at, path`, selection)
}

// AddChatFolder is idempotent.
func (s *Store) AddChatFolder(selection, path string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO chat_folders(selection,path,added_at) VALUES(?,?,?)`, selection, path, ts(time.Now()))
	return err
}

func (s *Store) ClearChatFolders(selection string) error {
	_, err := s.db.Exec(`DELETE FROM chat_folders WHERE selection=?`, selection)
	return err
}

// Get returns "" if the key is absent.
func (s *Store) Get(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM kv WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) Set(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO kv(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// MoveAssessment re-files an issue's assessment under another epic key.
// A missing row is not an error.
func (s *Store) MoveAssessment(issueKey, epicKey string) error {
	_, err := s.db.Exec(`UPDATE assessments SET epic_key=? WHERE issue_key=?`, epicKey, issueKey)
	return err
}

type SuggestionItem struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// Suggestion is a proposed grouping of no-epic tickets: Kind "existing" (attach to
// EpicKey) or "new" (create an epic from Title/DescriptionMD).
type Suggestion struct {
	ID                                    int64
	BoardID                               int
	Kind                                  string
	EpicKey, Title, DescriptionMD, Reason string
	Items                                 []SuggestionItem
	CreatedAt                             time.Time
}

func (s *Store) ClearSuggestions(boardID int) error {
	_, err := s.db.Exec(`DELETE FROM suggestions WHERE board_id=?`, boardID)
	return err
}

// AddSuggestions inserts all suggestions for a board in one transaction.
func (s *Store) AddSuggestions(boardID int, sg []Suggestion) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, x := range sg {
		items := x.Items
		if items == nil {
			items = []SuggestionItem{}
		}
		ij, err := json.Marshal(items)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO suggestions(board_id,kind,epic_key,title,description_md,reason,items,created_at)
VALUES(?,?,?,?,?,?,?,?)`, boardID, x.Kind, x.EpicKey, x.Title, x.DescriptionMD, x.Reason, string(ij), ts(x.CreatedAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Suggestions returns a board's suggestions, oldest first.
func (s *Store) Suggestions(boardID int) ([]Suggestion, error) {
	rows, err := s.db.Query(`SELECT id,board_id,kind,epic_key,title,description_md,reason,items,created_at
FROM suggestions WHERE board_id=? ORDER BY created_at, id`, boardID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Suggestion
	for rows.Next() {
		var x Suggestion
		var ij, c string
		if err := rows.Scan(&x.ID, &x.BoardID, &x.Kind, &x.EpicKey, &x.Title, &x.DescriptionMD, &x.Reason, &ij, &c); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ij), &x.Items); err != nil {
			return nil, err
		}
		if x.CreatedAt, err = parseTS(c); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// DeleteSuggestion removes one suggestion of a board; a missing one wraps ErrNotFound.
func (s *Store) DeleteSuggestion(boardID int, id int64) error {
	r, err := s.db.Exec(`DELETE FROM suggestions WHERE board_id=? AND id=?`, boardID, id)
	if err != nil {
		return err
	}
	return rowsAffected(r, "suggestion", id)
}
