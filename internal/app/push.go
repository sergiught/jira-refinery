package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/adf"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

// PushDraft and PushEdit are the only code paths that write to JIRA.

type PushOpts struct{ AcceptStale, AcceptLoss bool }

func nonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// acquire marks id in flight; the returned release must be deferred.
func (s *Service) acquire(id string) (func(), error) {
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	if s.inFlight[id] {
		return nil, ErrPushInProgress
	}
	s.inFlight[id] = true
	return func() {
		s.pushMu.Lock()
		delete(s.inFlight, id)
		s.pushMu.Unlock()
	}, nil
}

// reassessEpic starts a best-effort pass over the missing or stale tickets of
// epicKey after a successful JIRA write. Errors never affect the push.
func (s *Service) reassessEpic(epicKey string) {
	if epicKey == "" {
		return
	}
	s.mu.Lock()
	_, ok := s.c.hasEpic(epicKey)
	s.mu.Unlock()
	if !ok {
		return
	}
	if err := s.AssessEpic(epicKey, true); err != nil {
		log.Error("assess after push failed", "epic", epicKey, "err", err)
	}
}

// PushDraft creates the draft in JIRA. A non-empty key means the issue was
// created in JIRA even if err is non-nil (e.g. the local draft delete failed).
func (s *Service) PushDraft(ctx context.Context, id int64) (string, error) {
	release, err := s.acquire(fmt.Sprintf("draft:%d", id))
	if err != nil {
		return "", err
	}
	defer release()
	d, err := s.store.Draft(id)
	if err != nil {
		return "", err
	}
	if d == nil {
		return "", fmt.Errorf("draft %d: %w", id, store.ErrNotFound)
	}
	if d.EpicKey == "" {
		return s.pushNoEpicDraft(ctx, id, d)
	}
	s.mu.Lock()
	epic, ok := s.c.hasEpic(d.EpicKey)
	s.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("%w: epic %q is not on the loaded board", ErrOrphanedDraft, d.EpicKey)
	}
	f := jira.IssueFields{
		ProjectKey: &epic.ProjectKey, IssueTypeID: nonEmpty(d.IssueTypeID), ParentKey: &epic.Key,
		Summary: &d.Summary, Priority: nonEmpty(d.Priority), Size: nonEmpty(d.Size),
	}
	if d.DescriptionMD != "" {
		if f.DescriptionADF, err = adf.FromMarkdown(d.DescriptionMD); err != nil {
			return "", err
		}
	}
	key, err := s.jira.CreateIssue(ctx, f)
	if err != nil {
		return "", s.wrap(err)
	}
	delErr := s.store.DeleteDraft(id)
	if delErr != nil {
		delErr = fmt.Errorf("issue %s created but draft %d not deleted: %w", key, id, delErr)
	}
	kids, refreshErr := s.jira.Children(ctx, []string{epic.Key})
	if refreshErr == nil {
		s.mu.Lock()
		if kids == nil {
			kids = []jira.Issue{}
		}
		s.c.children[epic.Key] = kids
		s.mu.Unlock()
	}
	s.publish("draft.pushed", map[string]any{"id": id, "key": key})
	s.reassessEpic(epic.Key)
	if delErr != nil {
		return key, delErr
	}
	return key, s.wrap(refreshErr)
}

// pushNoEpicDraft creates a no-epic draft in JIRA with no parent and adds the
// new ticket to the top of the no-epic list. It does not reassess.
func (s *Service) pushNoEpicDraft(ctx context.Context, id int64, d *store.Draft) (string, error) {
	if !slices.Contains(s.Projects(), d.ProjectKey) {
		return "", fmt.Errorf("%w: project %q is not on the loaded board", ErrOrphanedDraft, d.ProjectKey)
	}
	if d.Kind == "epic" {
		// Serialise with AttachToEpic so two writers never PUT the same key.
		releaseAttach, err := s.acquire("attach")
		if err != nil {
			return "", err
		}
		defer releaseAttach()
	}
	f := jira.IssueFields{
		ProjectKey: &d.ProjectKey, IssueTypeID: nonEmpty(d.IssueTypeID),
		Summary: &d.Summary, Priority: nonEmpty(d.Priority), Size: nonEmpty(d.Size),
	}
	if d.DescriptionMD != "" {
		var err error
		if f.DescriptionADF, err = adf.FromMarkdown(d.DescriptionMD); err != nil {
			return "", err
		}
	}
	key, err := s.jira.CreateIssue(ctx, f)
	if err != nil {
		return "", s.wrap(err)
	}
	var delErr error
	if err := s.store.DeleteDraft(id); err != nil {
		delErr = fmt.Errorf("issue %s created but draft %d not deleted: %w", key, id, err)
	}
	det, fetchErr := s.jira.Issue(ctx, key)
	if d.Kind == "epic" {
		return s.finishEpicPush(ctx, id, key, d, det, fetchErr, delErr)
	}
	if fetchErr == nil {
		s.mu.Lock()
		if s.c.noEpicIndex(key) < 0 {
			s.c.noEpic = append([]jira.Issue{det.Issue}, s.c.noEpic...)
			if s.c.noEpicAdded != nil {
				s.c.noEpicAdded[key] = true
			}
			delete(s.c.noEpicRemoved, key)
		}
		s.mu.Unlock()
	}
	s.publish("draft.pushed", map[string]any{"id": id, "key": key})
	s.publish("noepic.changed", map[string]any{})
	if delErr != nil {
		return key, delErr
	}
	return key, s.wrap(fetchErr)
}

// finishEpicPush registers the newly created epic and attaches the draft's
// tickets to it. The created epic is never deleted, even if attaches fail.
func (s *Service) finishEpicPush(ctx context.Context, id int64, epicKey string, d *store.Draft, det jira.IssueDetail, fetchErr, delErr error) (string, error) {
	if fetchErr != nil {
		// The epic exists in JIRA: register what we know so its tickets still attach.
		det.Issue = jira.Issue{Key: epicKey, Summary: d.Summary, ProjectKey: d.ProjectKey, IssueType: "Epic"}
	}
	s.mu.Lock()
	if _, ok := s.c.hasEpic(epicKey); !ok {
		s.c.epics = append(s.c.epics, det.Issue)
	}
	s.c.children[epicKey] = []jira.Issue{}
	s.mu.Unlock()
	res, err := s.attachLocked(ctx, d.TicketKeys, epicKey)
	s.publish("draft.pushed", map[string]any{"id": id, "key": epicKey})
	switch {
	case err != nil:
		return epicKey, err
	case delErr != nil:
		return epicKey, delErr
	case fetchErr != nil:
		return epicKey, s.wrap(fetchErr)
	case len(res.Failed)+len(res.Dropped) > 0:
		return epicKey, &AttachError{Result: res}
	}
	return epicKey, nil
}

func (s *Service) PushEdit(ctx context.Context, key string, opts PushOpts) error {
	release, err := s.acquire("edit:" + key)
	if err != nil {
		return err
	}
	defer release()
	e, err := s.store.Edit(key)
	if err != nil {
		return err
	}
	if e == nil {
		return fmt.Errorf("edit for %s: %w", key, store.ErrNotFound)
	}
	cur, err := s.fetchIssue(ctx, key)
	if err != nil {
		return err
	}
	if cur.Updated.After(e.BaseUpdated) && !opts.AcceptStale {
		return ErrStale
	}
	p := e.Proposed
	f := jira.IssueFields{Summary: p.Summary, Priority: p.Priority, Size: p.Size}
	if p.DescriptionMD != nil {
		_, unsupported, err := descMD(cur.Issue)
		if err != nil {
			return err
		}
		if len(unsupported) > 0 && !opts.AcceptLoss {
			return &LossyPushError{Unsupported: unsupported}
		}
		if f.DescriptionADF, err = adf.FromMarkdown(*p.DescriptionMD); err != nil {
			return err
		}
	}
	if err := s.jira.UpdateIssue(ctx, key, f); err != nil {
		return s.wrap(err)
	}
	delErr := s.store.DeleteEdit(key)
	// Refresh the ticket cache entry and the cached issue.
	if d, err := s.fetchIssue(ctx, key); err == nil {
		s.mu.Lock()
		s.c.replaceIssue(d.Issue)
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		delete(s.c.tickets, key)
		s.mu.Unlock()
	}
	s.publish("edit.pushed", map[string]any{"key": key})
	if is, ok := s.CachedIssue(key); ok {
		s.reassessEpic(is.ParentKey)
	}
	if delErr != nil {
		return fmt.Errorf("issue %s updated but edit not deleted: %w", key, delErr)
	}
	return nil
}
