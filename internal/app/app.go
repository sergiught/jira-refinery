// Package app is the service layer between HTTP/MCP and JIRA plus the local store.
package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/adf"
	"github.com/sergiught/jira-refinery/internal/board"
	"github.com/sergiught/jira-refinery/internal/events"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

// OrphansKey is the pseudo-epic that holds drafts whose epic left the cache.
const OrphansKey = "_orphans"

// NoEpicKey is the pseudo-epic for no-epic assessments and progress.
const NoEpicKey = "_noepic"

type JiraAPI interface {
	Boards(ctx context.Context) ([]jira.Board, error)
	BoardProjects(ctx context.Context, boardID int) ([]string, error)
	Epics(ctx context.Context, projectKeys []string) ([]jira.Issue, error)
	Children(ctx context.Context, epicKeys []string) ([]jira.Issue, error)
	DoneChildren(ctx context.Context, epicKeys []string) ([]jira.Issue, error)
	Issue(ctx context.Context, key string) (jira.IssueDetail, error)
	BoardFilter(ctx context.Context, boardID int) (int, error)
	NoEpic(ctx context.Context, scope string, limit int) ([]jira.Issue, bool, error)
	SetParent(ctx context.Context, key, parentKey string) error
	CreateMeta(ctx context.Context, projectKey string) (jira.CreateMeta, error)
	CreateIssue(ctx context.Context, f jira.IssueFields) (string, error)
	UpdateIssue(ctx context.Context, key string, f jira.IssueFields) error
	StatusHistory(ctx context.Context, issues []jira.Issue) (map[string][]jira.StatusChange, error)
}

type Service struct {
	jira      JiraAPI
	store     *store.Store
	hub       *events.Hub
	folder    string // launch folder, "" if none
	workspace string // fixed Claude cwd; chat session key
	home      string
	protected []string // dirs Claude must never be given

	mu      sync.Mutex
	c       cache
	loading int // board loads in progress, guarded by mu

	loadSeq      uint64             // bumped per stage-1 swap, guarded by mu
	noEpicCancel context.CancelFunc // cancels the running stage 2, guarded by mu
	doneCancel   context.CancelFunc // cancels the running stage 3, guarded by mu

	runner ClaudeRunner // guarded by mu

	pushMu   sync.Mutex
	inFlight map[string]bool

	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	asyncMu     sync.Mutex
	chatBusy    map[string]bool
	standupBusy map[string]bool
	splitBusy   map[string]bool
	active      map[string]context.CancelFunc // epics being assessed
	allCancel   context.CancelFunc            // non-nil while an assess-all runs
	progress    map[string]EpicProgress

	suggestCancel context.CancelFunc // non-nil while suggest-groups runs
	suggest       SuggestProgress
	suggestRun    uint64 // bumped per run; only the current run may set state
}

// Folders configures code-folder handling: Launch is the run-only launch
// folder ("" for none), Workspace the fixed Claude working directory, Home and
// Protected the inputs to folders.Validate.
type Folders struct {
	Launch, Workspace, Home string
	Protected               []string
}

func New(j JiraAPI, s *store.Store, h *events.Hub, f Folders) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		jira: j, store: s, hub: h, folder: f.Launch, workspace: f.Workspace, home: f.Home, protected: f.Protected, inFlight: map[string]bool{},
		rootCtx: ctx, rootCancel: cancel,
		chatBusy: map[string]bool{}, standupBusy: map[string]bool{}, splitBusy: map[string]bool{}, active: map[string]context.CancelFunc{}, progress: map[string]EpicProgress{},
		c: cache{children: map[string][]jira.Issue{}, tickets: map[string]ticketEntry{}},
	}
}

func (s *Service) publish(typ string, data any) { s.hub.Publish(events.Event{Type: typ, Data: data}) }

// wrap publishes jira.auth_error for unauthorized errors and returns err unchanged.
func (s *Service) wrap(err error) error {
	if errors.Is(err, jira.ErrUnauthorized) {
		s.publish("jira.auth_error", nil)
	}
	return err
}

func (s *Service) Boards(ctx context.Context) ([]jira.Board, error) {
	b, err := s.jira.Boards(ctx)
	return b, s.wrap(err)
}

func (s *Service) OpenBoard(ctx context.Context, boardID int) error {
	if err := s.load(ctx, boardID); err != nil {
		return err
	}
	if err := s.store.Set("last_board", strconv.Itoa(boardID)); err != nil {
		return err
	}
	s.publish("board.loaded", map[string]any{"boardId": boardID})
	return nil
}

func (s *Service) Refresh(ctx context.Context) error {
	id := s.CurrentBoard()
	if id == 0 {
		return errors.New("no board open")
	}
	if err := s.load(ctx, id); err != nil {
		return err
	}
	s.publish("board.loaded", map[string]any{"boardId": id})
	return nil
}

func (s *Service) CurrentBoard() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c.boardID
}

// Busy marks a board load as in progress until the returned func is called.
func (s *Service) Busy() (done func()) {
	s.mu.Lock()
	s.loading++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.loading--
			s.mu.Unlock()
		})
	}
}

// Loading reports whether a board load is in progress.
func (s *Service) Loading() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loading > 0
}

// loadTimeout bounds each load stage (board, then no-epic tickets).
var loadTimeout = 2 * time.Minute

const doneTimeoutMsg = "timed out after 2m; stats show open tickets only"

const noEpicTimeoutMsg = "timed out after 2m; the board is loaded without the no-epic list"

var errNoEpicPending = fmt.Errorf("%w: tickets without an epic are still loading", ErrValidation)

// loadProgress logs a stage transition and publishes load.progress.
func (s *Service) loadProgress(boardID int, stage, state string, count int, t time.Time) {
	ms := time.Since(t).Milliseconds()
	log.Info("load stage", "board", boardID, "stage", stage, "state", state, "count", count, "ms", ms)
	s.publish("load.progress", map[string]any{"boardId": boardID, "stage": stage, "state": state, "count": count, "ms": ms})
}

// stageErr turns a deadline error into a message naming the stage; other
// errors go through wrap.
func (s *Service) stageErr(ctx context.Context, stage string, boardID int, err error) error {
	if ctx.Err() == context.DeadlineExceeded {
		log.Error("board load timed out", "board", boardID, "stage", stage, "after", loadTimeout)
		return fmt.Errorf("board load timed out during %s after %s", stage, loadTimeout)
	}
	return s.wrap(err)
}

// load fetches the board without holding the lock, swaps the cache, then
// starts the no-epic stage in the background.
func (s *Service) load(ctx context.Context, boardID int) error {
	defer s.Busy()()
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	stage := "projects"
	t := time.Now()
	s.loadProgress(boardID, stage, "start", 0, t)
	projects, err := s.jira.BoardProjects(ctx, boardID)
	if err != nil {
		return s.stageErr(ctx, stage, boardID, err)
	}
	projectScope := ""
	if len(projects) > 0 {
		projectScope = fmt.Sprintf("project in (%s)", strings.Join(projects, ","))
	}
	scope := projectScope
	switch id, err := s.jira.BoardFilter(ctx, boardID); {
	case errors.Is(err, jira.ErrUnauthorized) || (err != nil && ctx.Err() != nil):
		return s.stageErr(ctx, stage, boardID, err)
	case err != nil:
		log.Warn("board filter unavailable, scoping by project", "board", boardID, "err", err)
	default:
		scope = fmt.Sprintf("filter = %d", id)
	}
	s.loadProgress(boardID, stage, "done", len(projects), t)

	stage, t = "epics", time.Now()
	s.loadProgress(boardID, stage, "start", 0, t)
	epics, err := s.jira.Epics(ctx, projects)
	if err != nil {
		return s.stageErr(ctx, stage, boardID, err)
	}
	s.loadProgress(boardID, stage, "done", len(epics), t)
	keys := make([]string, len(epics))
	for i, e := range epics {
		keys[i] = e.Key
	}

	stage, t = "children", time.Now()
	s.loadProgress(boardID, stage, "start", len(epics), t)
	var kids []jira.Issue
	if len(keys) > 0 {
		if kids, err = s.jira.Children(ctx, keys); err != nil {
			return s.stageErr(ctx, stage, boardID, err)
		}
	}
	s.loadProgress(boardID, stage, "done", len(kids), t)
	var meta jira.CreateMeta
	if len(projects) > 0 {
		if meta, err = s.jira.CreateMeta(ctx, projects[0]); err != nil {
			return s.stageErr(ctx, "children", boardID, err)
		}
	}
	children := map[string][]jira.Issue{}
	for _, k := range keys {
		children[k] = []jira.Issue{}
	}
	for _, k := range kids {
		if _, ok := children[k.ParentKey]; ok {
			children[k.ParentKey] = append(children[k.ParentKey], k)
		}
	}

	stage, t = "timings", time.Now()
	s.loadProgress(boardID, stage, "start", 0, t)
	timings, err := s.loadTimings(ctx, children)
	if err != nil {
		return s.stageErr(ctx, stage, boardID, err)
	}
	s.loadProgress(boardID, stage, "done", len(timings), t)

	noEpicCtx, noEpicCancel := context.WithTimeout(s.rootCtx, loadTimeout)
	doneCtx, doneCancel := context.WithTimeout(s.rootCtx, loadTimeout)
	s.mu.Lock()
	s.loadSeq++
	seq := s.loadSeq
	if s.noEpicCancel != nil {
		s.noEpicCancel()
	}
	s.noEpicCancel = noEpicCancel
	if s.doneCancel != nil {
		s.doneCancel()
	}
	s.doneCancel = doneCancel
	var prevDone map[string][]jira.Issue
	var prevNoEpic []jira.Issue
	var prevTrunc bool
	var prevRemoved, prevAdded map[string]bool
	if s.c.boardID == boardID {
		prevNoEpic, prevTrunc = s.c.noEpic, s.c.noEpicTruncated
		// A still-pending stage 2 leaves markers for edits already applied to
		// the retained list; the new stage 2 must honour them too.
		prevRemoved, prevAdded = s.c.noEpicRemoved, s.c.noEpicAdded
		// Stats keep their last known done side, cycle times included, until
		// the new stage 3 lands.
		prevDone = s.c.done
		open := openKeys(children)
		for _, kids := range prevDone {
			for _, k := range kids {
				if open[k.Key] {
					continue // reopened: its stage-1 timing, or none, wins
				}
				if t, ok := s.c.timings[k.Key]; ok {
					timings[k.Key] = t
				}
			}
		}
	}
	if prevRemoved == nil {
		prevRemoved = map[string]bool{}
	}
	if prevAdded == nil {
		prevAdded = map[string]bool{}
	}
	s.c = cache{boardID: boardID, projects: projects, epics: epics, children: children, noEpic: prevNoEpic, noEpicTruncated: prevTrunc, done: prevDone, donePending: true, noEpicPending: true, noEpicRemoved: prevRemoved, noEpicAdded: prevAdded, meta: meta, timings: timings, tickets: map[string]ticketEntry{}, loadSeq: seq}
	s.mu.Unlock()
	if !s.spawn(func() { s.loadNoEpic(noEpicCtx, boardID, seq, scope, projectScope) }) {
		noEpicCancel()
	}
	if !s.spawn(func() { s.loadDone(doneCtx, boardID, seq, keys) }) {
		doneCancel()
	}
	return nil
}

// reconcileNoEpic applies to the fetched list is the changes made to the
// retained list while the fetch ran: removed keys (attached or gone) are
// dropped, and added keys (pushed) are prepended in cur's order.
func reconcileNoEpic(is, cur []jira.Issue, removed, added map[string]bool) []jira.Issue {
	have := make(map[string]bool, len(is))
	for _, i := range is {
		have[i.Key] = true
	}
	var out []jira.Issue
	for _, i := range cur {
		if added[i.Key] && !have[i.Key] {
			out = append(out, i)
		}
	}
	for _, i := range is {
		if !removed[i.Key] {
			out = append(out, i)
		}
	}
	return out
}

// loadNoEpic is stage 2: it fetches the no-epic tickets and stores them unless
// a newer load replaced this one.
func (s *Service) loadNoEpic(ctx context.Context, boardID int, seq uint64, scope, projectScope string) {
	t := time.Now()
	s.loadProgress(boardID, "noepic", "start", 0, t)
	is, trunc, err := s.jira.NoEpic(ctx, scope, jira.NoEpicLimit)
	var apiErr *jira.APIError
	if errors.As(err, &apiErr) && apiErr.Status == 400 && scope != projectScope {
		log.Warn("board filter unavailable, scoping by project", "board", boardID, "err", err)
		is, trunc, err = s.jira.NoEpic(ctx, projectScope, jira.NoEpicLimit)
	}
	if ctx.Err() == context.Canceled {
		return // superseded by a newer load, or the service closed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.c.loadSeq != seq {
		return
	}
	switch {
	case err == nil:
		is = reconcileNoEpic(is, s.c.noEpic, s.c.noEpicRemoved, s.c.noEpicAdded)
	case ctx.Err() == context.DeadlineExceeded:
		log.Error("board load timed out", "board", boardID, "stage", "noepic", "after", loadTimeout)
		is, trunc, err = nil, false, errors.New(noEpicTimeoutMsg)
	default:
		log.Warn("tickets with no epic unavailable", "err", err)
		if errors.Is(err, jira.ErrUnauthorized) {
			s.publish("jira.auth_error", nil)
		}
		is, trunc = nil, false
	}
	s.c.noEpic, s.c.noEpicTruncated, s.c.noEpicErr, s.c.noEpicPending = is, trunc, err, false
	s.c.noEpicRemoved, s.c.noEpicAdded = nil, nil
	s.loadProgress(boardID, "noepic", "done", len(is), t)
	s.publish("noepic.changed", map[string]any{"boardId": boardID})
}

// NoEpicStatus reports whether the no-epic stage is still running and whether
// its result was cut at the limit.
func (s *Service) NoEpicStatus() (pending, truncated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c.noEpicPending, s.c.noEpicTruncated
}

// loadDone is stage 3: it fetches the finished children and their timings and
// stores them unless a newer load replaced this one. Finished children never
// become rows; only stats and the standup prompt read them.
func (s *Service) loadDone(ctx context.Context, boardID int, seq uint64, epicKeys []string) {
	t := time.Now()
	s.loadProgress(boardID, "done", "start", len(epicKeys), t)
	kids, err := s.jira.DoneChildren(ctx, epicKeys)
	var grouped map[string][]jira.Issue
	var timings map[string]board.Timing
	if err == nil {
		// Every epic asked about gets an entry, empty when nothing finished, so
		// "covered, none finished" differs from "not covered".
		grouped = make(map[string][]jira.Issue, len(epicKeys))
		for _, k := range epicKeys {
			grouped[k] = []jira.Issue{}
		}
		for _, k := range kids {
			grouped[k.ParentKey] = append(grouped[k.ParentKey], k)
		}
		timings, err = s.loadTimings(ctx, grouped)
	}
	if ctx.Err() == context.Canceled {
		return // superseded by a newer load, or the service closed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.c.loadSeq != seq {
		return
	}
	switch {
	case err == nil:
		// Readers use the timings map outside mu, so replace it, never write in place.
		// The previous done side's timings go too: a soft-failed history fetch
		// must not leave them behind.
		open := openKeys(s.c.children)
		merged := make(map[string]board.Timing, len(s.c.timings)+len(timings))
		maps.Copy(merged, s.c.timings)
		for _, kids := range s.c.done {
			for _, k := range kids {
				if !open[k.Key] {
					delete(merged, k.Key)
				}
			}
		}
		s.c.done = grouped
		for k, t := range timings {
			if !open[k] { // an open snapshot's timing wins
				merged[k] = t
			}
		}
		s.c.timings = merged
	case ctx.Err() == context.DeadlineExceeded:
		log.Error("board load timed out", "board", boardID, "stage", "done", "after", loadTimeout)
		err = errors.New(doneTimeoutMsg)
	default:
		log.Warn("finished tickets unavailable", "err", err)
		if errors.Is(err, jira.ErrUnauthorized) {
			s.publish("jira.auth_error", nil)
		}
	}
	s.c.doneErr, s.c.donePending = err, false
	s.loadProgress(boardID, "done", "done", len(kids), t)
	s.publish("done.changed", map[string]any{"boardId": boardID})
}

// DoneStatus reports whether the finished-children stage is still running and
// why it failed, if it did.
func (s *Service) DoneStatus() (pending bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c.donePending, s.c.doneErr
}

// doneWindow is how long a finished child still gets its history fetched.
const doneWindow = 90 * 24 * time.Hour

// loadTimings derives timings for started children (done ones only when
// recently updated). Only an auth failure or a cancelled or expired ctx is returned; anything else is logged
// and leaves the timings empty.
func (s *Service) loadTimings(ctx context.Context, children map[string][]jira.Issue) (map[string]board.Timing, error) {
	timings := map[string]board.Timing{}
	var eligible []jira.Issue
	now := time.Now()
	for _, kids := range children {
		for _, k := range kids {
			if k.StatusCategory == "new" || (k.StatusCategory == "done" && now.Sub(k.Updated) > doneWindow) {
				continue
			}
			eligible = append(eligible, k)
		}
	}
	if len(eligible) == 0 {
		return timings, nil
	}
	hist, err := s.jira.StatusHistory(ctx, eligible)
	if err != nil {
		if errors.Is(err, jira.ErrUnauthorized) || ctx.Err() != nil {
			return nil, err
		}
		log.Warn("status history unavailable", "err", err)
		return timings, nil
	}
	for _, k := range eligible {
		timings[k.Key] = board.DeriveTiming(k, hist[k.Key])
	}
	return timings, nil
}

// Meta returns the Story issue type metadata, else the first type, else zero.
func (s *Service) Meta() jira.IssueTypeMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.c.meta.IssueTypes {
		if t.Name == "Story" {
			return t
		}
	}
	if len(s.c.meta.IssueTypes) > 0 {
		return s.c.meta.IssueTypes[0]
	}
	return jira.IssueTypeMeta{}
}

// EpicTypeID is the ID of the issue type named "Epic" in create meta, "" if none.
func (s *Service) EpicTypeID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.c.meta.IssueTypes {
		if t.Name == "Epic" {
			return t.ID
		}
	}
	return ""
}

// Projects returns a copy of the board's project keys.
func (s *Service) Projects() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.c.projects...)
}

func (s *Service) IssueTypes() []jira.IssueTypeMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]jira.IssueTypeMeta(nil), s.c.meta.IssueTypes...)
}

type EpicView struct {
	Epic    jira.Issue
	Health  board.Health
	Summary *store.EpicSummary
	Standup *store.EpicStandup
	// Assessment is the epic's own description verdict, if any.
	Assessment *store.Assessment
	Stale      bool
}

func (s *Service) Epics() ([]EpicView, error) {
	s.mu.Lock()
	epics := append([]jira.Issue(nil), s.c.epics...)
	s.mu.Unlock()
	var out []EpicView
	for _, e := range epics {
		rows, err := s.EpicRows(e.Key)
		if err != nil {
			return nil, err
		}
		sum, err := s.store.EpicSummary(e.Key)
		if err != nil {
			return nil, err
		}
		sd, err := s.store.Standup(e.Key)
		if err != nil {
			return nil, err
		}
		ev := EpicView{Epic: e, Health: board.EpicHealth(rows), Summary: sum, Standup: sd}
		own, err := s.store.Assessments(e.Key)
		if err != nil {
			return nil, err
		}
		if a, ok := own[e.Key]; ok {
			ev.Assessment = &a
			ev.Stale = e.Updated.After(a.IssueUpdated)
		}
		out = append(out, ev)
	}
	orphans, err := s.orphanDrafts()
	if err != nil {
		return nil, err
	}
	if len(orphans) > 0 {
		out = append(out, EpicView{Epic: jira.Issue{Key: OrphansKey, Summary: "Orphaned drafts"}})
	}
	return out, nil
}

func (s *Service) orphanDrafts() ([]store.Draft, error) {
	drafts, err := s.store.Drafts()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Draft
	for _, d := range drafts {
		if d.EpicKey == "" {
			if !slices.Contains(s.c.projects, d.ProjectKey) {
				out = append(out, d)
			}
		} else if _, ok := s.c.hasEpic(d.EpicKey); !ok {
			out = append(out, d)
		}
	}
	return out, nil
}

func draftRow(d store.Draft) board.Row {
	return board.Row{Issue: jira.Issue{Summary: d.Summary, Priority: d.Priority, Size: d.Size}, DraftID: d.ID}
}

// openKeys is the set of keys among the open children of any epic.
func openKeys(children map[string][]jira.Issue) map[string]bool {
	open := map[string]bool{}
	for _, kids := range children {
		for _, k := range kids {
			open[k.Key] = true
		}
	}
	return open
}

// doneStatusForStats is DoneStatus for stats: pending and failure matter only
// while the epic has no done side. A retained or landed one is shown as is.
func (s *Service) doneStatusForStats(epicKey string) (pending bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.c.done[epicKey]; ok {
		return false, nil
	}
	return s.c.donePending, s.c.doneErr
}

// doneRows builds rows from the cached finished children of an epic, with
// timing only: stats read them, nothing else does. A ticket also present among
// the open children of any epic, or among openRows (reopened since, possibly
// moved to another epic), is skipped.
func (s *Service) doneRows(epicKey string, openRows []board.Row) []board.Row {
	s.mu.Lock()
	kids := append([]jira.Issue(nil), s.c.done[epicKey]...)
	open := openKeys(s.c.children)
	for _, r := range openRows {
		open[r.Issue.Key] = true
	}
	for _, k := range s.c.noEpic {
		open[k.Key] = true // reopened with its epic cleared
	}
	timings := s.c.timings
	s.mu.Unlock()
	now := time.Now()
	rows := make([]board.Row, 0, len(kids))
	for _, k := range kids {
		if open[k.Key] {
			continue // reopened: the open side wins
		}
		r := board.Row{Issue: k}
		if t, ok := timings[k.Key]; ok {
			r.ApplyTiming(t, now)
		}
		rows = append(rows, r)
	}
	return rows
}

func (s *Service) EpicRows(epicKey string) ([]board.Row, error) {
	if epicKey == NoEpicKey {
		return nil, fmt.Errorf("%w: use NoEpicRows for tickets with no epic", ErrValidation)
	}
	if epicKey == OrphansKey {
		orphans, err := s.orphanDrafts()
		if err != nil {
			return nil, err
		}
		rows := []board.Row{}
		for _, d := range orphans {
			rows = append(rows, draftRow(d))
		}
		return rows, nil
	}
	s.mu.Lock()
	kids := append([]jira.Issue(nil), s.c.children[epicKey]...)
	timings := s.c.timings
	s.mu.Unlock()
	now := time.Now()
	assess, err := s.store.Assessments(epicKey)
	if err != nil {
		return nil, err
	}
	editKeys, err := s.store.EditKeys()
	if err != nil {
		return nil, err
	}
	rows := []board.Row{}
	for _, k := range kids {
		r := board.Row{Issue: k, Flags: board.LocalFlags(k)}
		r.HasEdit = editKeys[k.Key]
		if a, ok := assess[k.Key]; ok {
			r.Assessment = &a
			r.Stale = k.Updated.After(a.IssueUpdated)
		}
		if t, ok := timings[k.Key]; ok {
			r.ApplyTiming(t, now)
		}
		rows = append(rows, r)
	}
	drafts, err := s.store.Drafts()
	if err != nil {
		return nil, err
	}
	for _, d := range drafts {
		if d.EpicKey == epicKey {
			rows = append(rows, draftRow(d))
		}
	}
	return rows, nil
}

// NoEpicRows lists no-epic drafts of the board's projects, then the cached
// tickets that have no parent.
func (s *Service) NoEpicRows() ([]board.Row, error) {
	rows, _, _, err := s.NoEpicList()
	return rows, err
}

// NoEpicList is NoEpicRows plus the pending and truncated flags, all read from
// one snapshot of the cache.
func (s *Service) NoEpicList() ([]board.Row, bool, bool, error) {
	s.mu.Lock()
	tickets := append([]jira.Issue(nil), s.c.noEpic...)
	projects := append([]string(nil), s.c.projects...)
	noEpicErr := s.c.noEpicErr
	pending, truncated := s.c.noEpicPending, s.c.noEpicTruncated
	s.mu.Unlock()
	if noEpicErr != nil {
		return nil, false, false, fmt.Errorf("tickets with no epic unavailable: %w", noEpicErr)
	}
	assess, err := s.store.Assessments(NoEpicKey)
	if err != nil {
		return nil, false, false, err
	}
	drafts, err := s.store.Drafts()
	if err != nil {
		return nil, false, false, err
	}
	rows := []board.Row{}
	for _, d := range drafts {
		if d.EpicKey != "" || !slices.Contains(projects, d.ProjectKey) {
			continue
		}
		r := draftRow(d)
		if d.Kind == "epic" {
			r.Issue.IssueType = "Epic"
		}
		r.Issue.ProjectKey = d.ProjectKey
		rows = append(rows, r)
	}
	editKeys, err := s.store.EditKeys()
	if err != nil {
		return nil, false, false, err
	}
	for _, k := range tickets {
		r := board.Row{Issue: k, Flags: board.LocalFlags(k)}
		r.HasEdit = editKeys[k.Key]
		if a, ok := assess[k.Key]; ok {
			r.Assessment = &a
			r.Stale = k.Updated.After(a.IssueUpdated)
		}
		rows = append(rows, r)
	}
	return rows, pending, truncated, nil
}

// AttentionRow is a ticket needing attention plus the epic it belongs to.
type AttentionRow struct {
	Row         board.Row
	EpicKey     string
	EpicSummary string
}

// Attention lists blocked, stuck, not-ready and stale tickets across every epic
// and the no-epic bucket, most urgent first.
func (s *Service) Attention() ([]AttentionRow, error) {
	s.mu.Lock()
	epics := append([]jira.Issue(nil), s.c.epics...)
	s.mu.Unlock()
	out := []AttentionRow{}
	add := func(rows []board.Row, key, summary string) {
		for _, r := range rows {
			if r.NeedsAttention() {
				out = append(out, AttentionRow{Row: r, EpicKey: key, EpicSummary: summary})
			}
		}
	}
	for _, e := range epics {
		if e.Key == OrphansKey {
			continue
		}
		rows, err := s.EpicRows(e.Key)
		if err != nil {
			return nil, err
		}
		add(rows, e.Key, e.Summary)
	}
	if rows, err := s.NoEpicRows(); err != nil {
		log.Warn("attention: no-epic rows", "err", err)
	} else {
		add(rows, "", "No epic")
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := out[i].Row.AttentionRank(), out[j].Row.AttentionRank()
		if ri != rj {
			return ri < rj
		}
		return keyLess(out[i].Row.Issue.Key, out[j].Row.Issue.Key)
	})
	return out, nil
}

// keyLess orders issue keys by project prefix, then numerically (PAY-8 before PAY-11).
func keyLess(a, b string) bool {
	pa, na, oka := splitKey(a)
	pb, nb, okb := splitKey(b)
	if !oka || !okb {
		return a < b
	}
	if pa != pb {
		return pa < pb
	}
	return na < nb
}

func splitKey(k string) (string, int, bool) {
	i := strings.LastIndex(k, "-")
	if i < 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(k[i+1:])
	return k[:i], n, err == nil
}

// StatsView is an epic's stats plus the state of the finished-children stage
// they depend on.
type StatsView struct {
	board.Stats
	DonePending bool
	DoneErr     string
}

// EpicStats summarises an epic's children, open and finished. The orphans
// pseudo-epic has none.
func (s *Service) EpicStats(epicKey string) (StatsView, error) {
	if epicKey == OrphansKey {
		return StatsView{}, nil
	}
	s.mu.Lock()
	_, ok := s.c.hasEpic(epicKey)
	s.mu.Unlock()
	if !ok {
		return StatsView{}, fmt.Errorf("epic %s: %w", epicKey, store.ErrNotFound)
	}
	rows, doneRows, pending, doneErr, err := s.statsInputs(epicKey)
	if err != nil {
		return StatsView{}, err
	}
	v := StatsView{Stats: board.EpicStats(append(rows, doneRows...), time.Now()), DonePending: pending}
	if doneErr != nil {
		v.DoneErr = doneErr.Error()
	}
	return v, nil
}

// statsInputs collects an epic's open rows and finished rows plus the finished
// side's status, retrying (bounded) if a board refresh swapped the cache while
// collecting so all inputs come from one load.
func (s *Service) statsInputs(epicKey string) (rows, done []board.Row, pending bool, doneErr, err error) {
	const tries = 3
	for range tries {
		s.mu.Lock()
		seq := s.c.loadSeq
		s.mu.Unlock()
		if rows, err = s.EpicRows(epicKey); err != nil {
			return nil, nil, false, nil, err
		}
		// Read status before done rows: if stage 3 lands in between, worst
		// case pending with full rows (corrected on done.changed), never zero
		// done with pending false.
		pending, doneErr = s.doneStatusForStats(epicKey)
		done = s.doneRows(epicKey, rows)
		s.mu.Lock()
		same := s.c.loadSeq == seq
		s.mu.Unlock()
		if same {
			break
		}
	}
	return rows, done, pending, doneErr, nil
}

func (s *Service) Tickets(epicKey, groupBy string, weakOnly bool) ([]board.Group, error) {
	rows, err := s.EpicRows(epicKey)
	if err != nil {
		return nil, err
	}
	m := s.Meta()
	order := m.Priorities
	if groupBy == "size" {
		order = m.Sizes
	}
	return board.GroupRows(rows, groupBy, order, weakOnly), nil
}

type TicketView struct {
	Detail      jira.IssueDetail
	Markdown    string
	Unsupported []string
	Flags       []string
	Assessment  *store.Assessment
	Stale       bool
	Edit        *store.ProposedEdit
	EditStale   bool
	EditDiff    []board.DiffLine
}

// fetchIssue reads an issue live and refreshes the ticket cache.
func (s *Service) fetchIssue(ctx context.Context, key string) (jira.IssueDetail, error) {
	d, err := s.jira.Issue(ctx, key)
	if err != nil {
		return jira.IssueDetail{}, s.wrap(err)
	}
	s.mu.Lock()
	s.c.tickets[key] = ticketEntry{detail: d, at: time.Now()}
	s.mu.Unlock()
	return d, nil
}

func descMD(d jira.Issue) (string, []string, error) {
	if len(d.DescriptionADF) == 0 {
		return "", nil, nil
	}
	return adf.ToMarkdown(d.DescriptionADF)
}

func (s *Service) Ticket(ctx context.Context, key string) (TicketView, error) {
	s.mu.Lock()
	d, ok := s.c.ticket(key, time.Now())
	s.mu.Unlock()
	if !ok {
		var err error
		if d, err = s.fetchIssue(ctx, key); err != nil {
			return TicketView{}, err
		}
	}
	v := TicketView{Detail: d, Flags: board.LocalFlags(d.Issue)}
	var err error
	if v.Markdown, v.Unsupported, err = descMD(d.Issue); err != nil {
		return TicketView{}, err
	}
	{
		owner := d.ParentKey
		if owner == "" {
			owner = NoEpicKey
		}
		as, err := s.store.Assessments(owner)
		if err != nil {
			return TicketView{}, err
		}
		if a, ok := as[key]; ok {
			v.Assessment = &a
			v.Stale = d.Updated.After(a.IssueUpdated)
		}
	}
	if v.Edit, err = s.store.Edit(key); err != nil {
		return TicketView{}, err
	}
	if v.Edit != nil {
		v.EditStale = d.Updated.After(v.Edit.BaseUpdated)
		if v.Edit.Proposed.DescriptionMD != nil && v.Edit.Base.DescriptionMD != nil {
			v.EditDiff = board.DiffLines(*v.Edit.Base.DescriptionMD, *v.Edit.Proposed.DescriptionMD)
		}
	}
	return v, nil
}

// Edit returns the pending proposed edit for key, or nil if none.
func (s *Service) Edit(key string) (*store.ProposedEdit, error) { return s.store.Edit(key) }

func (s *Service) CachedIssue(key string) (jira.Issue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.c.hasEpic(key); ok {
		return e, true
	}
	for _, rows := range s.c.children {
		for _, r := range rows {
			if r.Key == key {
				return r, true
			}
		}
	}
	if i := s.c.noEpicIndex(key); i >= 0 {
		return s.c.noEpic[i], true
	}
	return jira.Issue{}, false
}
