// Package app is the service layer between HTTP/MCP and JIRA plus the local store.
package app

import (
	"context"
	"errors"
	"fmt"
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
	Issue(ctx context.Context, key string) (jira.IssueDetail, error)
	NoEpic(ctx context.Context, projectKeys []string) ([]jira.Issue, error)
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

// load fetches everything without holding the lock, then swaps the cache.
func (s *Service) load(ctx context.Context, boardID int) error {
	defer s.Busy()()
	projects, err := s.jira.BoardProjects(ctx, boardID)
	if err != nil {
		return s.wrap(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type noEpicResult struct {
		issues []jira.Issue
		err    error
	}
	noEpicCh := make(chan noEpicResult, 1)
	go func() {
		is, err := s.jira.NoEpic(ctx, projects)
		noEpicCh <- noEpicResult{is, err}
	}()
	epics, err := s.jira.Epics(ctx, projects)
	if err != nil {
		return s.wrap(err)
	}
	keys := make([]string, len(epics))
	for i, e := range epics {
		keys[i] = e.Key
	}
	var kids []jira.Issue
	if len(keys) > 0 {
		if kids, err = s.jira.Children(ctx, keys); err != nil {
			return s.wrap(err)
		}
	}
	var meta jira.CreateMeta
	if len(projects) > 0 {
		if meta, err = s.jira.CreateMeta(ctx, projects[0]); err != nil {
			return s.wrap(err)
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
	timings, err := s.loadTimings(ctx, children)
	if err != nil {
		return s.wrap(err)
	}
	ne := <-noEpicCh
	if errors.Is(ne.err, jira.ErrUnauthorized) {
		return s.wrap(ne.err)
	}
	if ne.err != nil {
		log.Warn("tickets with no epic unavailable", "err", ne.err)
		ne.issues = nil
	}
	s.mu.Lock()
	s.c = cache{boardID: boardID, projects: projects, epics: epics, children: children, noEpic: ne.issues, noEpicErr: ne.err, meta: meta, timings: timings, tickets: map[string]ticketEntry{}}
	s.mu.Unlock()
	return nil
}

// doneWindow is how long a finished child still gets its history fetched.
const doneWindow = 90 * 24 * time.Hour

// loadTimings derives timings for started children (done ones only when
// recently updated). Only an auth failure is returned; anything else is logged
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
		if errors.Is(err, jira.ErrUnauthorized) {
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
	rows := []board.Row{}
	for _, k := range kids {
		r := board.Row{Issue: k, Flags: board.LocalFlags(k)}
		if ed, err := s.store.Edit(k.Key); err != nil {
			return nil, err
		} else {
			r.HasEdit = ed != nil
		}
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
	s.mu.Lock()
	tickets := append([]jira.Issue(nil), s.c.noEpic...)
	projects := append([]string(nil), s.c.projects...)
	noEpicErr := s.c.noEpicErr
	s.mu.Unlock()
	if noEpicErr != nil {
		return nil, fmt.Errorf("tickets with no epic unavailable: %w", noEpicErr)
	}
	assess, err := s.store.Assessments(NoEpicKey)
	if err != nil {
		return nil, err
	}
	drafts, err := s.store.Drafts()
	if err != nil {
		return nil, err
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
	for _, k := range tickets {
		r := board.Row{Issue: k, Flags: board.LocalFlags(k)}
		if ed, err := s.store.Edit(k.Key); err != nil {
			return nil, err
		} else {
			r.HasEdit = ed != nil
		}
		if a, ok := assess[k.Key]; ok {
			r.Assessment = &a
			r.Stale = k.Updated.After(a.IssueUpdated)
		}
		rows = append(rows, r)
	}
	return rows, nil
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

// EpicStats summarises an epic's children. The orphans pseudo-epic has none.
func (s *Service) EpicStats(epicKey string) (board.Stats, error) {
	if epicKey == OrphansKey {
		return board.Stats{}, nil
	}
	s.mu.Lock()
	_, ok := s.c.hasEpic(epicKey)
	s.mu.Unlock()
	if !ok {
		return board.Stats{}, fmt.Errorf("epic %s: %w", epicKey, store.ErrNotFound)
	}
	rows, err := s.EpicRows(epicKey)
	if err != nil {
		return board.Stats{}, err
	}
	return board.EpicStats(rows, time.Now()), nil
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
