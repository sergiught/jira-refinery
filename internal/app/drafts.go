package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sergiught/jira-refinery/internal/store"
)

var (
	ErrValidation     = errors.New("validation failed")
	ErrOrphanedDraft  = errors.New("orphaned draft")
	ErrStale          = errors.New("ticket changed in JIRA since edit was proposed")
	ErrPushInProgress = errors.New("push already in progress")
	ErrLossyPush      = errors.New("push would drop unsupported content")
)

func validateChoice(what, v string, allowed []string) error {
	if v == "" || len(allowed) == 0 || slices.Contains(allowed, v) {
		return nil
	}
	return fmt.Errorf("%w: invalid %s %q (allowed: %s)", ErrValidation, what, v, strings.Join(allowed, ", "))
}

var errSummaryRequired = fmt.Errorf("%w: summary is required", ErrValidation)

func (s *Service) validateFields(priority, size string) error {
	m := s.Meta()
	if err := validateChoice("priority", priority, m.Priorities); err != nil {
		return err
	}
	return validateChoice("size", size, m.Sizes)
}

func (s *Service) validateDraft(d *store.Draft) error {
	if strings.TrimSpace(d.Summary) == "" {
		return errSummaryRequired
	}
	if d.EpicKey != "" {
		s.mu.Lock()
		_, ok := s.c.hasEpic(d.EpicKey)
		s.mu.Unlock()
		if !ok {
			return fmt.Errorf("%w: unknown epic %q", ErrValidation, d.EpicKey)
		}
		if d.Kind != "" || len(d.TicketKeys) > 0 {
			return fmt.Errorf("%w: a draft under an epic cannot be an epic or carry ticket keys", ErrValidation)
		}
		d.ProjectKey = ""
	} else {
		projects := s.Projects()
		if d.ProjectKey == "" && len(projects) > 0 {
			d.ProjectKey = projects[0]
		}
		if !slices.Contains(projects, d.ProjectKey) {
			return fmt.Errorf("%w: unknown project %q", ErrValidation, d.ProjectKey)
		}
		if d.Kind != "" && d.Kind != "epic" {
			return fmt.Errorf("%w: invalid kind %q (allowed: epic)", ErrValidation, d.Kind)
		}
		if d.Kind == "" && len(d.TicketKeys) > 0 {
			return fmt.Errorf("%w: only epic drafts can carry ticket keys", ErrValidation)
		}
		if d.Kind == "epic" {
			if d.IssueTypeID = s.EpicTypeID(); d.IssueTypeID == "" {
				return fmt.Errorf("%w: no Epic issue type in create metadata", ErrValidation)
			}
		}
	}
	if err := s.validateFields(d.Priority, d.Size); err != nil {
		return err
	}
	if d.IssueTypeID == "" {
		d.IssueTypeID = s.Meta().ID
	}
	return nil
}

func (s *Service) CreateDraft(d store.Draft) (int64, error) {
	if err := s.validateDraft(&d); err != nil {
		return 0, err
	}
	d.CreatedAt = time.Now()
	id, err := s.store.CreateDraft(d)
	if err != nil {
		return 0, err
	}
	s.publish("draft.created", map[string]any{"id": id, "epicKey": d.EpicKey})
	return id, nil
}

func (s *Service) UpdateDraft(d store.Draft) error {
	if err := s.validateDraft(&d); err != nil {
		return err
	}
	if err := s.store.UpdateDraft(d); err != nil {
		return err
	}
	s.publish("draft.updated", map[string]any{"id": d.ID, "epicKey": d.EpicKey})
	return nil
}

func (s *Service) DeleteDraft(id int64) error {
	d, err := s.store.Draft(id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteDraft(id); err != nil {
		return err
	}
	data := map[string]any{"id": id, "epicKey": ""}
	if d != nil {
		data["epicKey"] = d.EpicKey
	}
	s.publish("draft.deleted", data)
	return nil
}

// ProposeEdit reads the issue live (bypassing the ticket cache) to record the base.
func (s *Service) ProposeEdit(ctx context.Context, key string, f store.EditFields, replace bool) error {
	if f.Summary != nil && strings.TrimSpace(*f.Summary) == "" {
		return errSummaryRequired
	}
	if f.Priority != nil {
		if *f.Priority == "" {
			return fmt.Errorf("%w: priority must not be empty", ErrValidation)
		}
		if err := s.validateFields(*f.Priority, ""); err != nil {
			return err
		}
	}
	if f.Size != nil {
		// "" would be sent as an empty value, not null, so it is not a "clear".
		if *f.Size == "" {
			return fmt.Errorf("%w: size must not be empty", ErrValidation)
		}
		if err := s.validateFields("", *f.Size); err != nil {
			return err
		}
	}
	d, err := s.fetchIssue(ctx, key)
	if err != nil {
		return err
	}
	md, _, err := descMD(d.Issue)
	if err != nil {
		return err
	}
	sum, pri, size := d.Summary, d.Priority, d.Size
	e := store.ProposedEdit{
		IssueKey: key, Proposed: f,
		Base:        store.EditFields{Summary: &sum, DescriptionMD: &md, Priority: &pri, Size: &size},
		BaseUpdated: d.Updated, CreatedAt: time.Now(),
	}
	save := s.store.InsertEdit
	if replace {
		save = s.store.SaveEdit
	}
	if err := save(e); err != nil {
		return err
	}
	s.publish("edit.proposed", map[string]any{"key": key})
	return nil
}

func (s *Service) DiscardEdit(key string) error {
	if err := s.store.DeleteEdit(key); err != nil {
		return err
	}
	s.publish("edit.discarded", map[string]any{"key": key})
	return nil
}

// LossyPushError reports the unsupported node types a push would drop.
// It matches ErrLossyPush under errors.Is.
type LossyPushError struct{ Unsupported []string }

func (e *LossyPushError) Error() string {
	return fmt.Sprintf("%s: %s", ErrLossyPush, strings.Join(e.Unsupported, ", "))
}

func (e *LossyPushError) Is(target error) bool { return target == ErrLossyPush }

// Draft returns one draft, or a store.ErrNotFound-wrapped error.
func (s *Service) Draft(id int64) (*store.Draft, error) {
	d, err := s.store.Draft(id)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("draft %d: %w", id, store.ErrNotFound)
	}
	return d, nil
}
