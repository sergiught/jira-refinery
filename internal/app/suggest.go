package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

const suggestBatchSize = 50

// SuggestProgress is the state of the suggest-groups job.
type SuggestProgress struct {
	Done    int    `json:"done"` // tickets sent so far
	Total   int    `json:"total"`
	State   string `json:"state"` // "", queued|running|done|failed|cancelled
	Message string `json:"message,omitempty"`
}

// SuggestStatus returns the current suggest-groups progress.
func (s *Service) SuggestStatus() SuggestProgress {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	return s.suggest
}

func (s *Service) setSuggest(p SuggestProgress) {
	s.asyncMu.Lock()
	s.suggest = p
	if p.State != stateQueued && p.State != stateRunning {
		s.suggestCancel = nil // free before the terminal state is visible
	}
	s.asyncMu.Unlock()
	s.publish("suggest.progress", p)
}

// CancelSuggest cancels a running suggest-groups job; saved batches stay.
func (s *Service) CancelSuggest() {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	if s.suggestCancel != nil {
		s.suggestCancel()
	}
}

// SuggestGroups asks Claude to group the given cached no-epic tickets into
// existing or new epics, saving the suggestions under the current board.
// Unknown and duplicate keys are dropped.
func (s *Service) SuggestGroups(keys []string) error {
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	all, err := s.NoEpicRows()
	if err != nil {
		return err
	}
	byKey := map[string]jira.Issue{}
	for _, row := range nonDraft(all) {
		byKey[row.Issue.Key] = row.Issue
	}
	var todo []jira.Issue
	for _, k := range keys {
		if is, ok := byKey[k]; ok {
			todo = append(todo, is)
			delete(byKey, k)
		}
	}
	if len(todo) == 0 {
		return fmt.Errorf("%w: no cached no-epic tickets in selection", ErrValidation)
	}
	s.mu.Lock()
	boardID := s.c.boardID
	epics := append([]jira.Issue(nil), s.c.epics...)
	s.mu.Unlock()

	s.asyncMu.Lock()
	if s.suggestCancel != nil {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(s.rootCtx)
	s.suggestCancel = cancel
	s.suggest = SuggestProgress{Total: len(todo), State: stateQueued}
	s.asyncMu.Unlock()
	finish := func() {
		s.asyncMu.Lock()
		s.suggestCancel = nil
		s.asyncMu.Unlock()
		cancel()
	}
	if err := s.store.ClearSuggestions(boardID); err != nil {
		finish()
		s.setSuggest(SuggestProgress{Total: len(todo), State: stateFailed, Message: err.Error()})
		return err
	}
	s.publish("suggest.progress", s.SuggestStatus())
	if !s.spawn(func() {
		defer finish()
		s.runSuggest(ctx, r, boardID, epics, todo)
	}) {
		finish()
		s.setSuggest(SuggestProgress{Total: len(todo), State: stateCancelled})
		return errClosed
	}
	return nil
}

func clip(s string, n int) string {
	r := []rune(flatten(s))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

func (s *Service) runSuggest(ctx context.Context, r ClaudeRunner, boardID int, epics, todo []jira.Issue) {
	epicKeys := map[string]bool{}
	var eb strings.Builder
	for _, e := range epics {
		epicKeys[e.Key] = true
		md, _, _ := descMD(e)
		fmt.Fprintf(&eb, "%s — %s\n  %s\n", e.Key, flatten(e.Summary), clip(md, 200))
	}
	p := SuggestProgress{Total: len(todo), State: stateRunning}
	s.setSuggest(p)
	seen := map[string]bool{}
	for start := 0; start < len(todo); start += suggestBatchSize {
		if ctx.Err() != nil {
			s.setSuggest(SuggestProgress{Done: p.Done, Total: p.Total, State: stateCancelled})
			return
		}
		batch := todo[start:min(start+suggestBatchSize, len(todo))]
		if err := s.suggestBatch(ctx, r, boardID, eb.String(), epicKeys, batch, seen); err != nil {
			if ctx.Err() != nil {
				s.setSuggest(SuggestProgress{Done: p.Done, Total: p.Total, State: stateCancelled})
				return
			}
			log.Error("suggest failed", "err", err)
			s.setSuggest(SuggestProgress{Done: p.Done, Total: p.Total, State: stateFailed, Message: s.chatErrMessage(err)})
			return
		}
		p.Done += len(batch)
		s.setSuggest(p)
	}
	if ctx.Err() != nil {
		s.setSuggest(SuggestProgress{Done: p.Done, Total: p.Total, State: stateCancelled})
		return
	}
	p.State = stateDone
	s.setSuggest(p)
}

func (s *Service) suggestBatch(ctx context.Context, r ClaudeRunner, boardID int, epicsText string, epicKeys map[string]bool, batch []jira.Issue, seen map[string]bool) error {
	var tb strings.Builder
	inBatch := map[string]bool{}
	for _, is := range batch {
		inBatch[is.Key] = true
		md, _, _ := descMD(is)
		fmt.Fprintf(&tb, "%s [%s] %s | labels: %s\n  %s\n", is.Key, flatten(is.IssueType), flatten(is.Summary), flatten(strings.Join(is.Labels, ", ")), clip(md, 300))
	}
	fence := "```"
	for strings.Contains(tb.String(), fence) {
		fence += "`"
	}
	prompt := fmt.Sprintf("Open epics:\n%s\nTickets with no epic:\n%s\n%s%s\n", epicsText, fence, tb.String(), fence)
	res, err := r.Run(ctx, claude.Request{
		Mode: claude.ModeStructured, Prompt: prompt,
		AppendSystem: SuggestSystemPrompt, JSONSchema: json.RawMessage(suggestSchema),
	}, func(claude.Event) {})
	if err != nil {
		return err
	}
	var out struct {
		Suggestions []struct {
			Kind          string `json:"kind"`
			EpicKey       string `json:"epic_key"`
			Title         string `json:"title"`
			DescriptionMD string `json:"description_md"`
			Reason        string `json:"reason"`
			Tickets       []struct {
				Key    string `json:"key"`
				Reason string `json:"reason"`
			} `json:"tickets"`
		} `json:"suggestions"`
	}
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return fmt.Errorf("parse suggestions result: %w", err)
	}
	var save []store.Suggestion
	for _, sg := range out.Suggestions {
		switch sg.Kind {
		case "existing":
			if !epicKeys[sg.EpicKey] {
				continue
			}
		case "new":
			if strings.TrimSpace(sg.Title) == "" {
				continue
			}
		default:
			continue
		}
		x := store.Suggestion{BoardID: boardID, Kind: sg.Kind, Reason: sg.Reason}
		if sg.Kind == "existing" {
			x.EpicKey = sg.EpicKey
		} else {
			x.Title, x.DescriptionMD = strings.TrimSpace(sg.Title), sg.DescriptionMD
		}
		for _, t := range sg.Tickets {
			if !inBatch[t.Key] || seen[t.Key] {
				continue
			}
			seen[t.Key] = true
			x.Items = append(x.Items, store.SuggestionItem{Key: t.Key, Reason: t.Reason})
		}
		if len(x.Items) > 0 {
			save = append(save, x)
		}
	}
	if len(save) > 0 {
		if err := s.store.AddSuggestions(boardID, save); err != nil {
			return err
		}
	}
	s.publish("suggestions.saved", map[string]any{})
	return nil
}
