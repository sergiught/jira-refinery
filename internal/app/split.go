package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/store"
)

type SplitPiece struct {
	Summary       string `json:"summary"`
	DescriptionMD string `json:"description_md"`
	Size          string `json:"size"`
}

type SplitProposal struct {
	Pieces               []SplitPiece `json:"pieces"`
	TrimmedDescriptionMD string       `json:"trimmed_description_md"`
	Reason               string       `json:"reason"`
}

var errUnusableSplit = errors.New("Claude returned an unusable split") //nolint:staticcheck // ST1005: Claude is a proper noun; message is user-visible and asserted by tests

// SplitTicket asks Claude to split a ticket into 2-5 pieces. It runs inline on
// ctx and writes nothing: the caller creates drafts from the proposal.
func (s *Service) SplitTicket(ctx context.Context, key string) (SplitProposal, error) {
	r, err := s.getRunner()
	if err != nil {
		return SplitProposal{}, err
	}
	s.asyncMu.Lock()
	if s.splitBusy[key] {
		s.asyncMu.Unlock()
		return SplitProposal{}, ErrBusy
	}
	s.splitBusy[key] = true
	s.asyncMu.Unlock()
	defer func() {
		s.asyncMu.Lock()
		delete(s.splitBusy, key)
		s.asyncMu.Unlock()
	}()

	v, err := s.Ticket(ctx, key)
	if err != nil {
		return SplitProposal{}, err
	}
	s.mu.Lock()
	var ok bool
	if v.Detail.ParentKey == "" {
		ok = s.c.noEpicIndex(key) >= 0
	} else {
		_, ok = s.c.hasEpic(v.Detail.ParentKey)
	}
	s.mu.Unlock()
	if v.Detail.ParentKey == "" && !ok {
		return SplitProposal{}, fmt.Errorf("%w: ticket has no parent epic", ErrValidation)
	}
	if !ok {
		return SplitProposal{}, fmt.Errorf("%w: ticket's parent epic not on board", ErrValidation)
	}
	sizes := s.Meta().Sizes
	fence := "```"
	for strings.Contains(v.Markdown, fence) {
		fence += "`"
	}
	prompt := fmt.Sprintf("Ticket %s — %s\nAllowed sizes: %s\n\nDescription:\n%s\n%s\n%s\n",
		key, flatten(v.Detail.Summary), strings.Join(sizes, ", "), fence, v.Markdown, fence)
	res, err := r.Run(ctx, claude.Request{
		Mode: claude.ModeStructured, Prompt: prompt,
		AppendSystem: SplitSystemPrompt, JSONSchema: json.RawMessage(splitSchema),
	}, func(claude.Event) {})
	if err != nil {
		return SplitProposal{}, err
	}
	if err := ctx.Err(); err != nil {
		return SplitProposal{}, err
	}
	var out SplitProposal
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return SplitProposal{}, fmt.Errorf("parse split result: %w", err)
	}
	if len(out.Pieces) < 2 || len(out.Pieces) > 5 || strings.TrimSpace(out.TrimmedDescriptionMD) == "" {
		return SplitProposal{}, errUnusableSplit
	}
	for i, p := range out.Pieces {
		if strings.TrimSpace(p.Summary) == "" || strings.TrimSpace(p.DescriptionMD) == "" {
			return SplitProposal{}, errUnusableSplit
		}
		if !containsSize(sizes, p.Size) {
			out.Pieces[i].Size = ""
		}
	}
	return out, nil
}

func containsSize(sizes []string, s string) bool {
	for _, x := range sizes {
		if x == s {
			return true
		}
	}
	return false
}

// ProposeDescription proposes a new description for key. An existing pending
// edit keeps its other fields and its Base/BaseUpdated, so the push-time stale
// check still compares against the original base.
func (s *Service) ProposeDescription(ctx context.Context, key, md string) error {
	e, err := s.store.Edit(key)
	if err != nil {
		return err
	}
	if e == nil {
		return s.ProposeEdit(ctx, key, store.EditFields{DescriptionMD: &md}, true)
	}
	e.Proposed.DescriptionMD = &md
	if err := s.store.SaveEdit(*e); err != nil {
		return err
	}
	s.publish("edit.proposed", map[string]any{"key": key})
	return nil
}
