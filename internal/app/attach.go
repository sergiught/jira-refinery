package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/sergiught/jira-refinery/internal/jira"
)

// AttachResult reports what happened to each ticket in an attach.
type AttachResult struct {
	Epic    string            `json:"epic"`
	Added   []string          `json:"added"`
	Failed  map[string]string `json:"failed"`  // key → JIRA error message
	Dropped map[string]string `json:"dropped"` // key → why skipped
}

// AttachError is returned by an epic push when the epic was created but some
// tickets could not be attached to it.
type AttachError struct{ Result AttachResult }

func (e *AttachError) Error() string {
	r := e.Result
	return fmt.Sprintf("%d of %d added", len(r.Added), len(r.Added)+len(r.Failed)+len(r.Dropped))
}

// AttachToEpic sets epicKey as the parent of each listed no-epic ticket.
func (s *Service) AttachToEpic(ctx context.Context, keys []string, epicKey string) (AttachResult, error) {
	s.mu.Lock()
	_, ok := s.c.hasEpic(epicKey)
	s.mu.Unlock()
	if !ok {
		return AttachResult{}, fmt.Errorf("%w: epic %q is not on the loaded board", ErrValidation, epicKey)
	}
	release, err := s.acquire("attach")
	if err != nil {
		return AttachResult{}, err
	}
	defer release()
	return s.attachLocked(ctx, keys, epicKey)
}

// attachLocked is the attach core; the caller holds the attach/push lock.
func (s *Service) attachLocked(ctx context.Context, keys []string, epicKey string) (AttachResult, error) {
	res := AttachResult{Epic: epicKey, Added: []string{}, Failed: map[string]string{}, Dropped: map[string]string{}}
	changed := false
	defer func() {
		if changed {
			s.publish("noepic.changed", map[string]any{"epic": epicKey})
		}
	}()
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		s.mu.Lock()
		inCache := s.c.noEpicIndex(key) >= 0
		s.mu.Unlock()
		if !inCache {
			res.Dropped[key] = "no longer without an epic"
			continue
		}
		det, err := s.fetchIssue(ctx, key)
		if err != nil {
			var apiErr *jira.APIError
			switch {
			case errors.Is(err, jira.ErrUnauthorized):
				return res, err
			case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
				res.Dropped[key] = "not found"
				s.removeNoEpic(key)
				changed = true
			default:
				res.Failed[key] = err.Error()
			}
			continue
		}
		if det.ParentKey != "" {
			res.Dropped[key] = "no longer without an epic"
			continue
		}
		if det.StatusCategory == "done" {
			res.Dropped[key] = "closed"
			continue
		}
		if err := s.jira.SetParent(ctx, key, epicKey); err != nil {
			if errors.Is(err, jira.ErrUnauthorized) {
				return res, s.wrap(err)
			}
			res.Failed[key] = err.Error()
			continue
		}
		s.mu.Lock()
		if i := s.c.noEpicIndex(key); i >= 0 {
			is := s.c.noEpic[i]
			is.ParentKey = epicKey
			s.c.noEpic = slices.Delete(s.c.noEpic, i, i+1)
			s.c.children[epicKey] = append(s.c.children[epicKey], is)
		}
		delete(s.c.tickets, key)
		s.mu.Unlock()
		changed = true
		res.Added = append(res.Added, key)
		_ = s.store.MoveAssessment(key, epicKey) // best effort: the attach already happened
	}
	return res, nil
}

func (s *Service) removeNoEpic(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.c.noEpicIndex(key); i >= 0 {
		s.c.noEpic = slices.Delete(s.c.noEpic, i, i+1)
	}
	delete(s.c.tickets, key)
}
