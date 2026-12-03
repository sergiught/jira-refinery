package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/board"
	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

const assessBatchSize = 20

const (
	stateQueued    = "queued"
	stateRunning   = "running"
	stateDone      = "done"
	stateFailed    = "failed"
	stateCancelled = "cancelled"
)

type EpicProgress struct {
	Done, Total int
	State       string // "queued"|"running"|"done"|"failed"|"cancelled"
	Message     string // set on failed
}

type AssessStatus struct {
	Running bool
	Epics   map[string]EpicProgress
}

// AssessStatus returns a copy that is safe to read concurrently.
func (s *Service) AssessStatus() AssessStatus {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	st := AssessStatus{Running: len(s.active) > 0 || s.allCancel != nil, Epics: make(map[string]EpicProgress, len(s.progress))}
	for k, v := range s.progress {
		st.Epics[k] = v
	}
	return st
}

// setProgress records and publishes a state change. Caller must not hold asyncMu.
func (s *Service) setProgress(epic string, p EpicProgress) {
	s.asyncMu.Lock()
	s.progress[epic] = p
	s.asyncMu.Unlock()
	ev := map[string]any{"epic": epic, "done": p.Done, "total": p.Total, "state": p.State}
	if p.Message != "" {
		ev["message"] = p.Message
	}
	s.publish("assess.progress", ev)
}

// claimEpic marks an epic busy. Caller must hold asyncMu.
func (s *Service) claimEpic(parent context.Context, epic string) context.Context {
	ctx, cancel := context.WithCancel(parent)
	s.active[epic] = cancel
	s.progress[epic] = EpicProgress{State: stateQueued}
	return ctx
}

func (s *Service) AssessEpic(epicKey string, onlyMissingOrStale bool) error {
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	if epicKey == NoEpicKey {
		return fmt.Errorf("%w: use AssessNoEpic for tickets with no epic", ErrValidation)
	}
	s.asyncMu.Lock()
	if _, busy := s.active[epicKey]; busy {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	ctx := s.claimEpic(s.rootCtx, epicKey)
	s.asyncMu.Unlock()
	s.publish("assess.progress", map[string]any{"epic": epicKey, "done": 0, "total": 0, "state": stateQueued})
	if !s.spawn(func() { s.runEpic(ctx, r, epicKey, onlyMissingOrStale) }) {
		s.finishEpic(epicKey)
		s.setProgress(epicKey, EpicProgress{State: stateCancelled})
		return errClosed
	}
	return nil
}

// AssessIssue assesses one ticket, or an epic's own description. It claims the
// owning epic's slot, so the epic row shows progress and Cancel works.
func (s *Service) AssessIssue(key string) error {
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	var issue jira.Issue
	epicKey := ""
	s.mu.Lock()
	if e, ok := s.c.hasEpic(key); ok {
		issue, epicKey = e, e.Key
	} else {
	find:
		for ek, kids := range s.c.children {
			for _, k := range kids {
				if k.Key == key {
					issue, epicKey = k, ek
					break find
				}
			}
		}
		if epicKey == "" {
			if i := s.c.noEpicIndex(key); i >= 0 {
				issue, epicKey = s.c.noEpic[i], NoEpicKey
			}
		}
	}
	s.mu.Unlock()
	if epicKey == "" {
		return fmt.Errorf("issue %s: %w", key, store.ErrNotFound)
	}
	s.asyncMu.Lock()
	if _, busy := s.active[epicKey]; busy {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	ctx := s.claimEpic(s.rootCtx, epicKey)
	s.asyncMu.Unlock()
	s.publish("assess.progress", map[string]any{"epic": epicKey, "done": 0, "total": 0, "state": stateQueued})
	if !s.spawn(func() { s.runIssue(ctx, r, epicKey, issue) }) {
		s.finishEpic(epicKey)
		s.setProgress(epicKey, EpicProgress{State: stateCancelled})
		return errClosed
	}
	return nil
}

var errNoVerdict = errors.New("Claude returned no verdict") //nolint:staticcheck // ST1005: Claude is a proper noun; message is user-visible and asserted by tests

func (s *Service) runIssue(ctx context.Context, r ClaudeRunner, epic string, issue jira.Issue) {
	defer s.finishEpic(epic)
	if ctx.Err() != nil {
		s.setProgress(epic, EpicProgress{State: stateCancelled})
		return
	}
	p := EpicProgress{Total: 1, State: stateRunning}
	s.setProgress(epic, p)
	n, err := s.assessBatch(ctx, r, epic, []board.Row{{Issue: issue}})
	if err == nil && ctx.Err() == nil && n == 0 {
		err = errNoVerdict
	}
	if ctx.Err() != nil {
		s.setProgress(epic, EpicProgress{Total: 1, State: stateCancelled})
		return
	}
	if err != nil {
		log.Error("assess failed", "issue", issue.Key, "err", err)
		msg := errNoVerdict.Error()
		if !errors.Is(err, errNoVerdict) {
			msg = s.chatErrMessage(err)
		}
		s.setProgress(epic, EpicProgress{Total: 1, State: stateFailed, Message: msg})
		return
	}
	s.setProgress(epic, EpicProgress{Done: 1, Total: 1, State: stateDone})
}

func (s *Service) AssessAll() error {
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	views, err := s.Epics()
	if err != nil {
		return err
	}
	s.asyncMu.Lock()
	if s.allCancel != nil {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	allCtx, cancelAll := context.WithCancel(s.rootCtx)
	s.allCancel = cancelAll
	type job struct {
		key string
		ctx context.Context
	}
	var jobs []job
	for _, v := range views {
		k := v.Epic.Key
		if k == OrphansKey {
			continue
		}
		if _, busy := s.active[k]; busy {
			continue
		}
		jobs = append(jobs, job{k, s.claimEpic(allCtx, k)})
	}
	s.asyncMu.Unlock()
	for _, j := range jobs {
		s.publish("assess.progress", map[string]any{"epic": j.key, "done": 0, "total": 0, "state": stateQueued})
	}
	ok := s.spawn(func() {
		defer func() {
			cancelAll()
			s.asyncMu.Lock()
			s.allCancel = nil
			s.asyncMu.Unlock()
		}()
		ch := make(chan job)
		done := make(chan struct{})
		for i := 0; i < 2; i++ {
			go func() {
				defer func() { done <- struct{}{} }()
				for j := range ch {
					s.runEpic(j.ctx, r, j.key, true)
				}
			}()
		}
		for _, j := range jobs {
			ch <- j
		}
		close(ch)
		<-done
		<-done
	})
	if !ok {
		s.asyncMu.Lock()
		for _, j := range jobs {
			delete(s.active, j.key)
		}
		s.allCancel = nil
		s.asyncMu.Unlock()
		cancelAll()
		for _, j := range jobs {
			s.setProgress(j.key, EpicProgress{State: stateCancelled})
		}
		return errClosed
	}
	return nil
}

// CancelAssess cancels every running assessment, single-epic and assess-all.
func (s *Service) CancelAssess() {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	if s.allCancel != nil {
		s.allCancel()
	}
	for _, c := range s.active {
		c()
	}
}

func (s *Service) finishEpic(epic string) {
	s.asyncMu.Lock()
	if c, ok := s.active[epic]; ok {
		c()
		delete(s.active, epic)
	}
	s.asyncMu.Unlock()
}

type assessItem struct {
	Key     string   `json:"key"`
	Verdict string   `json:"verdict"`
	Missing []string `json:"missing"`
	Reason  string   `json:"reason"`
}

func validVerdict(v string) bool { return v == "ready" || v == "not_ready" }

func validMissing(m string) bool {
	return m == "context" || m == "acceptance_criteria" || m == "clear_ask"
}

func nonDraft(rows []board.Row) []board.Row {
	var out []board.Row
	for _, r := range rows {
		if r.DraftID == 0 {
			out = append(out, r)
		}
	}
	return out
}

func (s *Service) runEpic(ctx context.Context, r ClaudeRunner, epic string, onlyMissingOrStale bool) {
	defer s.finishEpic(epic)
	if ctx.Err() != nil {
		s.setProgress(epic, EpicProgress{State: stateCancelled})
		return
	}
	rows, err := s.EpicRows(epic)
	if err != nil {
		log.Error("assess failed", "epic", epic, "err", err)
		s.setProgress(epic, EpicProgress{State: stateFailed})
		return
	}
	var todo []board.Row
	if self, ok := s.epicSelfRow(epic); ok && (!onlyMissingOrStale || self.Assessment == nil || self.Stale) {
		todo = append(todo, self)
	}
	for _, row := range nonDraft(rows) {
		if onlyMissingOrStale && row.Assessment != nil && !row.Stale {
			continue
		}
		todo = append(todo, row)
	}
	if onlyMissingOrStale && len(todo) == 0 && s.summaryCurrent(epic) {
		s.setProgress(epic, EpicProgress{State: stateDone})
		return
	}
	if !s.runRows(ctx, r, epic, todo) {
		return
	}
	p := EpicProgress{Done: len(todo), Total: len(todo)}
	if s.summaryCurrent(epic) {
		p.State = stateDone
		s.setProgress(epic, p)
		return
	}
	if err := s.summarize(ctx, r, epic); err != nil {
		s.failRun(ctx, epic, p, err)
		return
	}
	p.State = stateDone
	s.setProgress(epic, p)
}

// summaryCurrent reports whether a stored summary exists whose input
// fingerprint matches the epic's current inputs. Legacy summaries (empty
// fingerprint) and any read error count as not current.
func (s *Service) summaryCurrent(epic string) bool {
	sum, err := s.store.EpicSummary(epic)
	if err != nil || sum == nil || sum.InputHash == "" {
		return false
	}
	h, err := s.summaryInputHash(epic)
	return err == nil && h == sum.InputHash
}

// summaryInputHash fingerprints everything the epic summary is written from.
// Reasons are excluded on purpose: Claude rewords them on every run.
func (s *Service) summaryInputHash(epic string) (string, error) {
	_, h, err := s.summaryInputs(epic)
	return h, err
}

// summaryInputs returns the non-draft rows the summary is built from and
// their fingerprint.
func (s *Service) summaryInputs(epic string) ([]board.Row, string, error) {
	rows, err := s.EpicRows(epic)
	if err != nil {
		return nil, "", err
	}
	rows = nonDraft(rows)
	var b strings.Builder
	if e, ok := s.CachedIssue(epic); ok {
		md, _, _ := descMD(e)
		b.WriteString(e.Key + "\x00" + e.Summary + "\x00" + md)
	} else {
		b.WriteString(epic)
	}
	// Hash in key order so a rank-only reorder does not invalidate the summary.
	sorted := append([]board.Row(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Issue.Key < sorted[j].Issue.Key })
	for _, row := range sorted {
		verdict, missing := "not assessed", ""
		if a := row.Assessment; a != nil {
			verdict = a.Verdict
			m := append([]string(nil), a.Missing...)
			sort.Strings(m)
			missing = strings.Join(m, ",")
		}
		b.WriteString("\n" + row.Issue.Key + "\x00" + row.Issue.Summary + "\x00" + verdict + "\x00" + missing)
	}
	h := sha256.Sum256([]byte(b.String()))
	return rows, hex.EncodeToString(h[:]), nil
}

// failRun records a failed or, if ctx is done, cancelled run.
func (s *Service) failRun(ctx context.Context, epic string, p EpicProgress, err error) {
	if ctx.Err() != nil {
		s.setProgress(epic, EpicProgress{Done: p.Done, Total: p.Total, State: stateCancelled})
		return
	}
	log.Error("assess failed", "epic", epic, "err", err)
	s.setProgress(epic, EpicProgress{Done: p.Done, Total: p.Total, State: stateFailed, Message: s.chatErrMessage(err)})
}

// runRows assesses todo in batches, publishing progress under epic. It returns
// false if it already set a failed or cancelled state.
func (s *Service) runRows(ctx context.Context, r ClaudeRunner, epic string, todo []board.Row) bool {
	p := EpicProgress{Total: len(todo), State: stateRunning}
	s.setProgress(epic, p)
	for start := 0; start < len(todo); start += assessBatchSize {
		end := min(start+assessBatchSize, len(todo))
		if _, err := s.assessBatch(ctx, r, epic, todo[start:end]); err != nil {
			s.failRun(ctx, epic, p, err)
			return false
		}
		p.Done = end
		s.setProgress(epic, p)
	}
	if ctx.Err() != nil {
		s.setProgress(epic, EpicProgress{Done: p.Done, Total: p.Total, State: stateCancelled})
		return false
	}
	return true
}

// AssessNoEpic checks the given cached no-epic tickets, in the order given.
// Unknown and duplicate keys are dropped.
func (s *Service) AssessNoEpic(keys []string) error {
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	all, err := s.NoEpicRows()
	if err != nil {
		return err
	}
	byKey := map[string]board.Row{}
	for _, row := range nonDraft(all) {
		byKey[row.Issue.Key] = row
	}
	var todo []board.Row
	for _, k := range keys {
		if row, ok := byKey[k]; ok {
			todo = append(todo, row)
			delete(byKey, k)
		}
	}
	if len(todo) == 0 {
		if pending, _ := s.NoEpicStatus(); pending && len(all) == 0 {
			return errNoEpicPending
		}
		return fmt.Errorf("%w: no cached no-epic tickets in selection", ErrValidation)
	}
	s.asyncMu.Lock()
	if _, busy := s.active[NoEpicKey]; busy {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	ctx := s.claimEpic(s.rootCtx, NoEpicKey)
	s.asyncMu.Unlock()
	s.publish("assess.progress", map[string]any{"epic": NoEpicKey, "done": 0, "total": 0, "state": stateQueued})
	if !s.spawn(func() {
		defer s.finishEpic(NoEpicKey)
		if ctx.Err() != nil {
			s.setProgress(NoEpicKey, EpicProgress{State: stateCancelled})
			return
		}
		if s.runRows(ctx, r, NoEpicKey, todo) {
			s.setProgress(NoEpicKey, EpicProgress{Done: len(todo), Total: len(todo), State: stateDone})
		}
	}) {
		s.finishEpic(NoEpicKey)
		s.setProgress(NoEpicKey, EpicProgress{State: stateCancelled})
		return errClosed
	}
	return nil
}

// epicSelfRow is the epic itself as a row, so an epic run also judges the
// epic's own description, not just its tickets.
func (s *Service) epicSelfRow(epic string) (board.Row, bool) {
	s.mu.Lock()
	e, ok := s.c.hasEpic(epic)
	s.mu.Unlock()
	if !ok {
		return board.Row{}, false
	}
	row := board.Row{Issue: e}
	if own, err := s.store.Assessments(epic); err == nil {
		if a, ok := own[epic]; ok {
			row.Assessment = &a
			row.Stale = assessmentStale(a, e)
		}
	}
	return row, true
}

// contentHash fingerprints what Claude sees when assessing an issue.
func contentHash(is jira.Issue) string {
	md, unsupported, err := descMD(is)
	if err != nil {
		md = ""
	}
	h := sha256.Sum256([]byte(is.Summary + "\x00" + md + "\x00" + is.Priority + "\x00" + is.Size + "\x00" + strings.Join(unsupported, ",")))
	return hex.EncodeToString(h[:])
}

// assessmentStale reports whether the issue changed since it was assessed.
// Pre-hash assessments fall back to JIRA's updated time.
func assessmentStale(a store.Assessment, is jira.Issue) bool {
	if a.ContentHash == "" {
		return is.Updated.After(a.IssueUpdated)
	}
	return contentHash(is) != a.ContentHash
}

const noDescReason = "The ticket has no description."

func rowDescMD(row board.Row) string {
	md, _, err := descMD(row.Issue)
	if err != nil {
		return ""
	}
	return md
}

func (s *Service) assessBatch(ctx context.Context, r ClaudeRunner, epic string, batch []board.Row) (int, error) {
	var b strings.Builder
	keys := map[string]jira.Issue{}
	shortcut := 0
	for _, row := range batch {
		is := row.Issue
		if md, unsupported, err := descMD(is); err == nil && strings.TrimSpace(md) == "" && len(unsupported) == 0 {
			if err := s.store.SaveAssessment(store.Assessment{
				IssueKey: is.Key, EpicKey: epic, Verdict: "not_ready",
				Reason: noDescReason, Missing: []string{"context", "acceptance_criteria", "clear_ask"},
				AssessedAt: time.Now().UTC(), IssueUpdated: is.Updated, ContentHash: contentHash(is),
			}); err != nil {
				return shortcut, err
			}
			shortcut++
			s.publish("assessment.saved", map[string]any{"issue_key": is.Key, "epic_key": epic})
			continue
		}
		keys[is.Key] = is
		fmt.Fprintf(&b, "### %s — %s\n%s/%s/%s\n\n%s\n\n", is.Key, is.Summary, is.Priority, is.Size, is.Status, rowDescMD(row))
	}
	if len(keys) == 0 {
		return shortcut, nil
	}
	res, err := r.Run(ctx, claude.Request{
		Mode: claude.ModeStructured, Prompt: b.String(),
		AppendSystem: AssessSystemPrompt, JSONSchema: json.RawMessage(assessSchema), Effort: "low",
	}, func(claude.Event) {})
	if err != nil {
		return shortcut, err
	}
	var out struct {
		Items []assessItem `json:"items"`
	}
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return shortcut, fmt.Errorf("parse assessment result: %w", err)
	}
	saved := map[string]bool{}
	defer func() {
		for k := range keys {
			if !saved[k] {
				log.Warn("no valid assess result", "epic", epic, "issue", k)
			}
		}
	}()
	for _, it := range out.Items {
		iss, ok := keys[it.Key]
		valid := ok && validVerdict(it.Verdict)
		for _, m := range it.Missing {
			valid = valid && validMissing(m)
		}
		if !valid {
			log.Warn("dropping invalid assess item", "epic", epic, "item", it)
			continue
		}
		if err := s.store.SaveAssessment(store.Assessment{
			IssueKey: it.Key, EpicKey: epic, Verdict: it.Verdict,
			Reason: it.Reason, Missing: it.Missing, AssessedAt: time.Now().UTC(), IssueUpdated: iss.Updated,
			ContentHash: contentHash(iss),
		}); err != nil {
			return shortcut + len(saved), err
		}
		saved[it.Key] = true
		s.publish("assessment.saved", map[string]any{"issue_key": it.Key, "epic_key": epic})
	}
	return shortcut + len(saved), nil
}

func (s *Service) summarize(ctx context.Context, r ClaudeRunner, epic string) error {
	rows, inputHash, err := s.summaryInputs(epic)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	var b strings.Builder
	if e, ok := s.CachedIssue(epic); ok {
		md, _, _ := descMD(e)
		fmt.Fprintf(&b, "Epic %s — %s\n\n%s\n\nTickets:\n", e.Key, e.Summary, md)
	} else {
		fmt.Fprintf(&b, "Epic %s\n\nTickets:\n", epic)
	}
	for _, row := range rows {
		if a := row.Assessment; a != nil {
			fmt.Fprintf(&b, "- %s — %s: %s (%s)\n", row.Issue.Key, row.Issue.Summary, a.Verdict, a.Reason)
		} else {
			fmt.Fprintf(&b, "- %s — %s: not assessed\n", row.Issue.Key, row.Issue.Summary)
		}
	}
	res, err := r.Run(ctx, claude.Request{
		Mode: claude.ModeStructured, Prompt: b.String(),
		AppendSystem: SummarySystemPrompt, JSONSchema: json.RawMessage(summarySchema), Effort: "low",
	}, func(claude.Event) {})
	if err != nil {
		return err
	}
	var out struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return fmt.Errorf("parse summary result: %w", err)
	}
	if out.Summary == "" {
		return errors.New("empty epic summary")
	}
	if err := s.store.SaveEpicSummary(store.EpicSummary{EpicKey: epic, Summary: out.Summary, InputHash: inputHash, CreatedAt: time.Now().UTC()}); err != nil {
		return err
	}
	s.publish("epic.summary", map[string]any{"epic_key": epic})
	return nil
}

// GenerateStandup asks Claude for a standup update on an epic and saves it.
// It returns once the run is spawned; the result arrives as epic.standup.
func (s *Service) GenerateStandup(epicKey string) error {
	s.mu.Lock()
	epic, ok := s.c.hasEpic(epicKey)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("epic %s: %w", epicKey, store.ErrNotFound)
	}
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	s.asyncMu.Lock()
	if s.standupBusy[epicKey] {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	s.standupBusy[epicKey] = true
	s.asyncMu.Unlock()
	release := func() {
		s.asyncMu.Lock()
		delete(s.standupBusy, epicKey)
		s.asyncMu.Unlock()
	}
	if !s.spawn(func() {
		defer release()
		ev := map[string]any{"epic_key": epicKey}
		if err := s.standup(s.rootCtx, r, epic); err != nil {
			ev["error"] = s.chatErrMessage(err)
		}
		s.publish("epic.standup", ev)
	}) {
		release()
		return errClosed
	}
	return nil
}

func (s *Service) standup(ctx context.Context, r ClaudeRunner, epic jira.Issue) error {
	rows, doneRows, pending, _, err := s.statsInputs(epic.Key)
	if err != nil {
		return err
	}
	if pending {
		return errors.New("finished tickets are still loading; try standup again in a moment")
	}
	now := time.Now()
	prev := board.PrevWorkdayStart(now)
	var b strings.Builder
	fmt.Fprintf(&b, "Epic %s — %s\nToday is %s. Changed since = moved into its current status on or after %s.\n\nTickets (key | summary | status | assignee | days in status | flags):\n",
		epic.Key, flatten(epic.Summary), now.Format("Mon 2006-01-02"), prev.Format("Mon 2006-01-02"))
	// Unlike every other view, standup also wants finished tickets, so one
	// that moved to Done since the previous workday still shows as changed.
	for _, row := range append(nonDraft(rows), doneRows...) {
		is := row.Issue
		assignee := flatten(is.Assignee)
		if strings.TrimSpace(assignee) == "" {
			assignee = "Unassigned"
		}
		fmt.Fprintf(&b, "%s | %s | %s | %s", is.Key, flatten(is.Summary), is.Status, assignee)
		if row.StatusSince != nil {
			fmt.Fprintf(&b, " | %dd in status", row.DaysInStatus)
		}
		if row.Stuck {
			b.WriteString(" | stuck")
		}
		if len(is.BlockedBy) > 0 {
			b.WriteString(" | blocked by " + strings.Join(is.BlockedBy, ","))
		}
		if row.StatusSince != nil && !row.StatusSince.Before(prev) {
			b.WriteString(" | changed since " + prev.Format("Mon 2006-01-02"))
		}
		b.WriteString("\n")
	}
	res, err := r.Run(ctx, claude.Request{
		Mode: claude.ModeStructured, Prompt: b.String(),
		AppendSystem: StandupSystemPrompt, JSONSchema: json.RawMessage(standupSchema),
	}, func(claude.Event) {})
	if err != nil {
		return err
	}
	var out struct {
		Standup string `json:"standup"`
	}
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return fmt.Errorf("parse standup result: %w", err)
	}
	if strings.TrimSpace(out.Standup) == "" {
		return errors.New("empty standup")
	}
	return s.store.SaveStandup(store.EpicStandup{EpicKey: epic.Key, Text: out.Standup, CreatedAt: time.Now().UTC()})
}

var flattenRE = strings.NewReplacer("\r", " ", "\n", " ", "|", " ")

// flatten keeps pasted text from forging columns or lines in a prompt table.
func flatten(s string) string { return flattenRE.Replace(s) }
