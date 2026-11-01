package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"tl-jira-view/internal/claude"
)

// ClaudeRunner is the subset of claude.Runner the service needs.
type ClaudeRunner interface {
	Run(ctx context.Context, req claude.Request, onEvent func(claude.Event)) (claude.Result, error)
}

var ErrBusy = errors.New("claude is already working on this")

var errNoRunner = errors.New("claude is not configured")

func (s *Service) SetRunner(r ClaudeRunner) {
	s.mu.Lock()
	s.runner = r
	s.mu.Unlock()
}

func (s *Service) getRunner() (ClaudeRunner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runner == nil {
		return nil, errNoRunner
	}
	return s.runner, nil
}

// Close cancels every chat and assessment goroutine and waits for them.
func (s *Service) Close() {
	s.asyncMu.Lock()
	s.rootCancel()
	s.asyncMu.Unlock()
	s.wg.Wait()
}

// spawn runs f in a tracked goroutine; false once the service is closed.
func (s *Service) spawn(f func()) bool {
	s.asyncMu.Lock()
	defer s.asyncMu.Unlock()
	if s.rootCtx.Err() != nil {
		return false
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		f()
	}()
	return true
}

var errClosed = errors.New("service is closed")

func parseSelection(sel string) (kind, key string, err error) {
	kind, key, ok := strings.Cut(sel, ":")
	if !ok || (kind != "epic" && kind != "ticket") || key == "" {
		return "", "", fmt.Errorf("%w: selection %q must be epic:KEY or ticket:KEY", ErrValidation, sel)
	}
	return kind, key, nil
}

func (s *Service) Chat(selection, message string) error {
	kind, key, err := parseSelection(selection)
	if err != nil {
		return err
	}
	r, err := s.getRunner()
	if err != nil {
		return err
	}
	summary := ""
	if is, ok := s.CachedIssue(key); ok {
		summary = is.Summary
	}
	resume, err := s.store.Session(s.folder, selection)
	if err != nil {
		return err
	}
	s.asyncMu.Lock()
	if s.chatBusy[selection] {
		s.asyncMu.Unlock()
		return ErrBusy
	}
	s.chatBusy[selection] = true
	s.asyncMu.Unlock()

	req := claude.Request{
		Mode:          claude.ModeChat,
		Prompt:        fmt.Sprintf("Current selection: %s %s %q. Use the tljv tools to read it.\n\n%s", kind, key, summary, message),
		AppendSystem:  ChatSystemPrompt,
		ResumeSession: resume,
	}
	ok := s.spawn(func() { s.runChat(r, selection, req) })
	if !ok {
		s.releaseChat(selection)
		return errClosed
	}
	return nil
}

func (s *Service) releaseChat(selection string) {
	s.asyncMu.Lock()
	delete(s.chatBusy, selection)
	s.asyncMu.Unlock()
}

func (s *Service) runChat(r ClaudeRunner, selection string, req claude.Request) {
	res, err := r.Run(s.rootCtx, req, func(ev claude.Event) {
		if ev.Kind == "text" || ev.Kind == "tool" {
			s.publish("chat.event", map[string]any{"selection": selection, "kind": ev.Kind, "text": ev.Text})
		}
	})
	if err == nil {
		if res.SessionID != "" {
			if serr := s.store.SetSession(s.folder, selection, res.SessionID); serr != nil {
				err = serr
			}
		}
	}
	s.releaseChat(selection)
	if err != nil {
		s.publish("chat.error", map[string]any{"selection": selection, "message": s.chatErrMessage(err)})
		return
	}
	s.publish("chat.done", map[string]any{"selection": selection})
}

func (s *Service) chatErrMessage(err error) string {
	switch {
	case errors.Is(err, claude.ErrNotInstalled):
		return "Claude CLI not found. Install Claude Code or set claude_bin in config."
	case errors.Is(err, claude.ErrNotLoggedIn):
		return "Claude CLI is not logged in. Run `claude` once in a terminal to log in."
	case s.rootCtx.Err() != nil || errors.Is(err, context.Canceled):
		return "Chat cancelled."
	}
	return err.Error()
}

// ResetChat forgets the stored Claude session for a selection.
func (s *Service) ResetChat(selection string) error {
	if _, _, err := parseSelection(selection); err != nil {
		return err
	}
	s.asyncMu.Lock()
	busy := s.chatBusy[selection]
	s.asyncMu.Unlock()
	if busy {
		return ErrBusy
	}
	return s.store.DeleteSession(s.folder, selection)
}
