package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/folders"
)

// ClaudeRunner is the subset of claude.Runner the service needs.
type ClaudeRunner interface {
	Run(ctx context.Context, req claude.Request, onEvent func(claude.Event)) (claude.Result, error)
}

var ErrBusy = errors.New("claude is already working on this")

// ErrNoBoard means a board-scoped operation ran with no board open.
var ErrNoBoard = errors.New("no board open")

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

// Rejected is a folder named in a chat message that may not be used.
type Rejected struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ChatAdded reports the folders a chat message added to its conversation.
type ChatAdded struct {
	Added    []string   `json:"added"`
	Rejected []Rejected `json:"rejected"`
}

// FolderEntry is one code folder and whether Claude can use it right now.
type FolderEntry struct {
	Path string `json:"path"`
	OK   bool   `json:"ok"`
}

// FolderSet is the code folders visible to one conversation. Launch.Path is
// empty when there is no launch folder.
type FolderSet struct {
	Launch FolderEntry   `json:"launch"`
	Board  []FolderEntry `json:"board"`
	Chat   []FolderEntry `json:"chat"`
}

// usable reports whether p validates to exactly p (the rule effectiveDirs uses).
func (s *Service) usable(p string) bool {
	v, err := folders.Validate(p, s.home, s.protected)
	return err == nil && v == p
}

func (s *Service) entries(paths []string) []FolderEntry {
	out := make([]FolderEntry, 0, len(paths))
	for _, p := range paths {
		out = append(out, FolderEntry{Path: p, OK: s.usable(p)})
	}
	return out
}

// CodeFolders returns the launch folder, the current board's folders and the
// selection's chat folders, each marked usable or not. Slices are never nil.
func (s *Service) CodeFolders(selection string) FolderSet {
	fs := FolderSet{Board: []FolderEntry{}, Chat: []FolderEntry{}}
	if s.folder != "" {
		fs.Launch = FolderEntry{Path: s.folder, OK: s.usable(s.folder)}
	}
	if id := s.CurrentBoard(); id != 0 {
		if b, err := s.store.BoardFolders(id); err == nil {
			fs.Board = s.entries(b)
		}
	}
	if selection != "" {
		if c, err := s.store.ChatFolders(selection); err == nil {
			fs.Chat = s.entries(c)
		}
	}
	return fs
}

// Home is the user's home folder, the root for folder browsing.
func (s *Service) Home() string { return s.home }

// ValidateFolder applies the code-folder rules to raw without saving it.
func (s *Service) ValidateFolder(raw string) (string, error) {
	return folders.Validate(raw, s.home, s.protected)
}

// AddBoardFolder validates raw and saves it for the current board.
func (s *Service) AddBoardFolder(raw string) (string, error) {
	id := s.CurrentBoard()
	if id == 0 {
		return "", ErrNoBoard
	}
	p, err := folders.Validate(raw, s.home, s.protected)
	if err != nil {
		return "", err
	}
	return p, s.store.AddBoardFolder(id, p)
}

// RemoveBoardFolder forgets a saved folder of the current board.
func (s *Service) RemoveBoardFolder(path string) error {
	id := s.CurrentBoard()
	if id == 0 {
		return ErrNoBoard
	}
	return s.store.RemoveBoardFolder(id, path)
}

// effectiveDirs is launch + board + chat folders, de-duplicated, each
// re-validated so vanished or newly forbidden folders are skipped.
func (s *Service) effectiveDirs(selection string) []string {
	fs := s.CodeFolders(selection)
	all := append(append([]FolderEntry{fs.Launch}, fs.Board...), fs.Chat...)
	var out []string
	seen := map[string]bool{}
	for _, e := range all {
		if e.Path == "" || !e.OK || seen[e.Path] {
			continue
		}
		seen[e.Path] = true
		out = append(out, e.Path)
	}
	return out
}

// addChatFolders saves valid folders named in message. Tokens that do not
// exist, or are absolute paths outside home (probably prose), are ignored;
// other forbidden ones are reported.
func (s *Service) addChatFolders(selection, message string) (ChatAdded, error) {
	res := ChatAdded{Added: []string{}, Rejected: []Rejected{}}
	have := map[string]bool{}
	saved, err := s.store.ChatFolders(selection)
	if err != nil {
		return res, err
	}
	for _, p := range saved {
		have[p] = true
	}
	for _, tok := range folders.FindPaths(message) {
		p, err := folders.Validate(tok, s.home, s.protected)
		switch {
		case errors.Is(err, folders.ErrMissing):
		case err != nil:
			reason := strings.TrimPrefix(err.Error(), folders.ErrNotAllowed.Error()+": ")
			if reason == folders.ReasonOutsideHome && strings.HasPrefix(tok, "/") {
				continue // probably prose like "/etc"
			}
			res.Rejected = append(res.Rejected, Rejected{Path: tok, Reason: reason})
		case !have[p]:
			if err := s.store.AddChatFolder(selection, p); err != nil {
				return res, err
			}
			have[p] = true
			res.Added = append(res.Added, p)
		}
	}
	return res, nil
}

func (s *Service) Chat(selection, message string) (ChatAdded, error) {
	var none ChatAdded
	kind, key, err := parseSelection(selection)
	if err != nil {
		return none, err
	}
	r, err := s.getRunner()
	if err != nil {
		return none, err
	}
	summary := ""
	if is, ok := s.CachedIssue(key); ok {
		summary = is.Summary
	}
	resume, err := s.store.Session(s.workspace, selection)
	if err != nil {
		return none, err
	}
	s.asyncMu.Lock()
	if s.chatBusy[selection] {
		s.asyncMu.Unlock()
		return none, ErrBusy
	}
	s.chatBusy[selection] = true
	s.asyncMu.Unlock()

	added, err := s.addChatFolders(selection, message)
	if err != nil {
		s.releaseChat(selection)
		return none, err
	}
	dirs := s.effectiveDirs(selection)
	line := "No code folders are available in this conversation; answer from JIRA only."
	var shown []string
	for _, d := range dirs {
		if strings.IndexFunc(d, unicode.IsControl) < 0 {
			shown = append(shown, d)
		}
	}
	if len(shown) > 0 {
		line = "Code folders you can read: " + strings.Join(shown, ", ") + "."
	}

	req := claude.Request{
		Mode:          claude.ModeChat,
		Prompt:        fmt.Sprintf("Current selection: %s %s %q. Use the refinery tools to read it.\n%s\n\n%s", kind, key, summary, line, message),
		AppendSystem:  ChatSystemPrompt,
		ResumeSession: resume,
		AddDirs:       dirs,
	}
	ok := s.spawn(func() { s.runChat(r, selection, req) })
	if !ok {
		s.releaseChat(selection)
		return none, errClosed
	}
	return added, nil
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
			if serr := s.store.SetSession(s.workspace, selection, res.SessionID); serr != nil {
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
	if err := s.store.DeleteSession(s.workspace, selection); err != nil {
		return err
	}
	return s.store.ClearChatFolders(selection)
}
