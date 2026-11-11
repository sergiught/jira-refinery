package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/folders"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/store"
)

const maxBody = 1 << 20

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr maps service errors to HTTP statuses.
func writeErr(w http.ResponseWriter, err error) {
	body := map[string]any{"error": err.Error()}
	status := http.StatusInternalServerError
	var lossy *app.LossyPushError
	var apiErr *jira.APIError
	switch {
	case errors.As(err, &lossy):
		status = http.StatusConflict
		body["code"] = "lossy"
		u := lossy.Unsupported
		if u == nil {
			u = []string{}
		}
		body["unsupported"] = u
	case errors.Is(err, app.ErrStale):
		status = http.StatusConflict
		body["code"] = "stale"
	case errors.Is(err, app.ErrValidation):
		status = http.StatusBadRequest
	case errors.Is(err, folders.ErrMissing), errors.Is(err, folders.ErrNotAllowed):
		status = http.StatusBadRequest
	case errors.Is(err, app.ErrNoBoard):
		status = http.StatusConflict
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, app.ErrBusy), errors.Is(err, app.ErrPushInProgress), errors.Is(err, app.ErrOrphanedDraft):
		status = http.StatusConflict
	case errors.Is(err, jira.ErrUnauthorized):
		status = http.StatusBadGateway
		body["code"] = "jira_auth"
	case errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500:
		status = http.StatusBadGateway
		body["code"] = "jira_rejected"
	}
	writeJSON(w, status, body)
}

type badRequestError struct{ msg string }

func (e badRequestError) Error() string { return e.msg }

// decode reads a capped JSON body into v. An empty body leaves v untouched.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return badRequestError{"invalid JSON body: " + err.Error()}
	}
	return nil
}

// h adapts a handler that returns an error; it writes 200 {"ok":true} when out is nil.
func h(f func(w http.ResponseWriter, r *http.Request) (status int, out any, err error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, out, err := f(w, r)
		if err != nil {
			var br badRequestError
			if errors.As(err, &br) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": br.msg})
				return
			}
			writeErr(w, err)
			return
		}
		if out == nil {
			out = map[string]bool{"ok": true}
		}
		writeJSON(w, status, out)
	}
}

var issueKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[0-9]+$`)

var errBadKey = badRequestError{"invalid ticket key"}

func pathKey(r *http.Request) (string, error) {
	k := r.PathValue("key")
	if !issueKeyRe.MatchString(k) {
		return "", errBadKey
	}
	return k, nil
}

// epicPathKey is pathKey that also accepts the _orphans pseudo-epic.
func epicPathKey(r *http.Request) (string, error) {
	if k := r.PathValue("key"); k == app.OrphansKey {
		return k, nil
	}
	return pathKey(r)
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, badRequestError{"invalid id"}
	}
	return id, nil
}

func (s *server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/events", s.events)

	mux.HandleFunc("GET /api/info", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		boards, err := s.svc.Boards(r.Context())
		if err != nil {
			return 0, nil, err
		}
		return 200, map[string]any{"home": s.svc.Home(), "board": s.svc.CurrentBoard(), "boards": boards}, nil
	}))
	mux.HandleFunc("GET /api/loading", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		return 200, map[string]bool{"loading": s.svc.Loading()}, nil
	}))
	mux.HandleFunc("POST /api/board", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			ID int `json:"id"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.OpenBoard(r.Context(), in.ID)
	}))
	mux.HandleFunc("POST /api/refresh", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		return 200, nil, s.svc.Refresh(r.Context())
	}))
	mux.HandleFunc("GET /api/epics", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		v, err := s.svc.Epics()
		return 200, v, err
	}))
	mux.HandleFunc("GET /api/epics/{key}/tickets", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := epicPathKey(r)
		if err != nil {
			return 0, nil, err
		}
		q := r.URL.Query()
		v, err := s.svc.Tickets(key, q.Get("group"), q.Get("weak") == "1")
		return 200, v, err
	}))
	mux.HandleFunc("GET /api/epics/{key}/stats", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := epicPathKey(r)
		if err != nil {
			return 0, nil, err
		}
		v, err := s.svc.EpicStats(key)
		return 200, v, err
	}))
	mux.HandleFunc("POST /api/epics/{key}/standup", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := pathKey(r)
		if err != nil {
			return 0, nil, err
		}
		return 202, nil, s.svc.GenerateStandup(key)
	}))
	mux.HandleFunc("GET /api/tickets/{key}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := pathKey(r)
		if err != nil {
			return 0, nil, err
		}
		v, err := s.svc.Ticket(r.Context(), key)
		return 200, v, err
	}))
	mux.HandleFunc("GET /api/meta", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		m := s.svc.Meta()
		return 200, map[string]any{"issue_types": s.svc.IssueTypes(), "sizes": m.Sizes, "priorities": m.Priorities, "projects": s.svc.Projects(), "epic_type_id": s.svc.EpicTypeID()}, nil
	}))

	mux.HandleFunc("GET /api/drafts/{id}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		id, err := pathID(r)
		if err != nil {
			return 0, nil, err
		}
		d, err := s.svc.Draft(id)
		return 200, d, err
	}))
	mux.HandleFunc("POST /api/drafts", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var d store.Draft
		if err := decode(w, r, &d); err != nil {
			return 0, nil, err
		}
		d.ID = 0
		id, err := s.svc.CreateDraft(d)
		return 201, map[string]int64{"id": id}, err
	}))
	mux.HandleFunc("PUT /api/drafts/{id}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		id, err := pathID(r)
		if err != nil {
			return 0, nil, err
		}
		var d store.Draft
		if err := decode(w, r, &d); err != nil {
			return 0, nil, err
		}
		d.ID = id
		return 200, nil, s.svc.UpdateDraft(d)
	}))
	mux.HandleFunc("DELETE /api/drafts/{id}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		id, err := pathID(r)
		if err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.DeleteDraft(id)
	}))
	mux.HandleFunc("POST /api/drafts/{id}/push", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		id, err := pathID(r)
		if err != nil {
			return 0, nil, err
		}
		key, err := s.svc.PushDraft(context.WithoutCancel(r.Context()), id) // a browser disconnect must not abort a JIRA write mid-flight (retry could duplicate)
		if key != "" {
			// The issue exists in JIRA; only local cleanup failed.
			out := map[string]any{"key": key}
			if err != nil {
				out["warning"] = err.Error()
				var ae *app.AttachError
				if errors.As(err, &ae) {
					out["result"] = ae.Result
				}
			}
			return 200, out, nil
		}
		if err != nil {
			return 0, nil, err
		}
		return 200, map[string]string{"key": key}, nil
	}))

	mux.HandleFunc("POST /api/edits/{key}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := pathKey(r)
		if err != nil {
			return 0, nil, err
		}
		var in struct {
			DescriptionMD string `json:"description_md"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		if strings.TrimSpace(in.DescriptionMD) == "" {
			return 0, nil, badRequestError{"description_md must not be empty"}
		}
		return 200, nil, s.svc.ProposeDescription(r.Context(), key, in.DescriptionMD)
	}))
	mux.HandleFunc("DELETE /api/edits/{key}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := pathKey(r)
		if err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.DiscardEdit(key)
	}))
	mux.HandleFunc("POST /api/edits/{key}/push", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := pathKey(r)
		if err != nil {
			return 0, nil, err
		}
		var in struct {
			AcceptStale bool `json:"accept_stale"`
			AcceptLoss  bool `json:"accept_loss"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.PushEdit(context.WithoutCancel(r.Context()), key, app.PushOpts{AcceptStale: in.AcceptStale, AcceptLoss: in.AcceptLoss})
	}))

	mux.HandleFunc("POST /api/tickets/{key}/split", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		key, err := pathKey(r)
		if err != nil {
			return 0, nil, err
		}
		p, err := s.svc.SplitTicket(r.Context(), key)
		return 200, p, err
	}))

	mux.HandleFunc("GET /api/folders", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		return 200, s.svc.CodeFolders(r.URL.Query().Get("selection")), nil
	}))
	mux.HandleFunc("POST /api/folders", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			Path string `json:"path"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		p, err := s.svc.AddBoardFolder(in.Path)
		if err != nil {
			return 0, nil, err
		}
		return 200, map[string]string{"path": p}, nil
	}))
	mux.HandleFunc("DELETE /api/folders", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			Path string `json:"path"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.RemoveBoardFolder(in.Path)
	}))
	mux.HandleFunc("GET /api/fs/dirs", h(s.fsDirs))

	mux.HandleFunc("POST /api/chat", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct{ Selection, Message string }
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		added, err := s.svc.Chat(in.Selection, in.Message)
		if err != nil {
			return 0, nil, err
		}
		return 202, added, nil
	}))
	mux.HandleFunc("POST /api/chat/reset", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct{ Selection string }
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.ResetChat(in.Selection)
	}))

	mux.HandleFunc("POST /api/assess", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			Keys               *[]string `json:"keys"`
			Issue              string    `json:"issue"`
			Epic               string    `json:"epic"`
			OnlyMissingOrStale bool      `json:"only_missing_or_stale"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		var err error
		if in.Keys != nil && len(*in.Keys) == 0 {
			return 0, nil, badRequestError{"no tickets selected"}
		}
		if in.Keys != nil {
			err = s.svc.AssessNoEpic(*in.Keys)
		} else if in.Issue != "" {
			err = s.svc.AssessIssue(in.Issue)
		} else if in.Epic != "" {
			err = s.svc.AssessEpic(in.Epic, in.OnlyMissingOrStale)
		} else {
			err = s.svc.AssessAll()
		}
		if err != nil {
			return 0, nil, err
		}
		return 202, nil, nil
	}))
	mux.HandleFunc("POST /api/assess/cancel", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		s.svc.CancelAssess()
		return 200, nil, nil
	}))
	mux.HandleFunc("GET /api/assess/status", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		return 200, s.svc.AssessStatus(), nil
	}))

	mux.HandleFunc("GET /api/noepic", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		rows, err := s.svc.NoEpicRows()
		if err != nil {
			return 0, nil, err
		}
		pending, truncated := s.svc.NoEpicStatus()
		return 200, map[string]any{"rows": rows, "truncated": truncated, "loading": pending}, nil
	}))
	mux.HandleFunc("GET /api/attention", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		rows, err := s.svc.Attention()
		if err != nil {
			return 0, nil, err
		}
		return 200, map[string]any{"rows": rows}, nil
	}))
	mux.HandleFunc("POST /api/noepic/attach", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			Keys []string `json:"keys"`
			Epic string   `json:"epic"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		if len(in.Keys) == 0 {
			return 0, nil, badRequestError{"no tickets selected"}
		}
		// a browser disconnect must not abort JIRA writes mid-flight
		res, err := s.svc.AttachToEpic(context.WithoutCancel(r.Context()), in.Keys, in.Epic)
		if err != nil {
			return 0, nil, err
		}
		return 200, res, nil
	}))
	mux.HandleFunc("POST /api/noepic/epic-text", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			Keys []string `json:"keys"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		if len(in.Keys) == 0 {
			return 0, nil, badRequestError{"no tickets selected"}
		}
		v, err := s.svc.DraftEpicText(r.Context(), in.Keys)
		if err != nil {
			return 0, nil, err
		}
		return 200, v, nil
	}))
	mux.HandleFunc("POST /api/suggest", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in struct {
			Keys []string `json:"keys"`
		}
		if err := decode(w, r, &in); err != nil {
			return 0, nil, err
		}
		if len(in.Keys) == 0 {
			return 0, nil, badRequestError{"no tickets selected"}
		}
		return 202, nil, s.svc.SuggestGroups(in.Keys)
	}))
	mux.HandleFunc("POST /api/suggest/cancel", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		s.svc.CancelSuggest()
		return 200, nil, nil
	}))
	mux.HandleFunc("GET /api/suggest/status", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		return 200, s.svc.SuggestStatus(), nil
	}))
	mux.HandleFunc("GET /api/suggestions", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		v, err := s.svc.Suggestions()
		if err != nil {
			return 0, nil, err
		}
		return 200, v, nil
	}))
	mux.HandleFunc("DELETE /api/suggestions/{id}", h(func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		id, err := pathID(r)
		if err != nil {
			return 0, nil, err
		}
		return 200, nil, s.svc.DismissSuggestion(id)
	}))
}
