package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/charmbracelet/log"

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
			s.removeNoEpic(key)
			changed = true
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
		is := det.Issue
		is.ParentKey = epicKey
		s.mu.Lock()
		if i := s.c.noEpicIndex(key); i >= 0 {
			s.c.noEpic = slices.Delete(s.c.noEpic, i, i+1)
			if s.c.noEpicRemoved != nil {
				s.c.noEpicRemoved[key] = true
			}
			delete(s.c.noEpicAdded, key)
		}
		// Stage 2 may have dropped the key already (the index saw the new
		// parent), so the epic's children are updated regardless.
		if kids, ok := s.c.children[epicKey]; ok && !slices.ContainsFunc(kids, func(k jira.Issue) bool { return k.Key == key }) {
			s.c.children[epicKey] = append(kids, is)
		}
		delete(s.c.tickets, key)
		s.mu.Unlock()
		changed = true
		res.Added = append(res.Added, key)
		if err := s.store.MoveAssessment(key, epicKey); err != nil { // best effort: the attach already happened
			log.Warn("move assessment failed", "issue", key, "epic", epicKey, "err", err)
		}
	}
	return res, nil
}

func (s *Service) removeNoEpic(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.c.noEpicIndex(key); i >= 0 {
		s.c.noEpic = slices.Delete(s.c.noEpic, i, i+1)
		if s.c.noEpicRemoved != nil {
			s.c.noEpicRemoved[key] = true
		}
		delete(s.c.noEpicAdded, key)
	}
	delete(s.c.tickets, key)
}
