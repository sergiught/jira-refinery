// Package claude runs the locally installed claude CLI headless with a
// locked-down tool set: only Read, Grep, Glob and the app's own MCP tools,
// and never anything that can read the app's config or data directories.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type Runner struct {
	Bin, Dir, Model string
	MCPConfig       string        // path to the 0600 file from WriteMCPConfig
	DenyReadPaths   []string      // e.g. ~/.config/refinery/**, ~/.local/share/refinery/**
	Env             []string      // child environment; nil inherits ours
	Timeout         time.Duration // per-run limit; 0 means 15 minutes
}

type Mode int

const (
	ModeChat Mode = iota
	ModeStructured
)

type Request struct {
	Mode          Mode
	Prompt        string
	AppendSystem  string          // ModeStructured: replaces the default system prompt (--system-prompt); ModeChat: appended (--append-system-prompt)
	Effort        string          // --effort, any mode; empty = claude default
	ResumeSession string          // ModeChat only
	JSONSchema    json.RawMessage // ModeStructured only
	AddDirs       []string        // ModeChat only: extra readable code folders (--add-dir)
}

type Event struct {
	Kind      string // "text" | "tool" | "session"
	Text      string // assistant text, or tool name for "tool"
	SessionID string
}

type Result struct {
	SessionID, Text string
	Structured      json.RawMessage
}

var (
	ErrNotInstalled = errors.New("claude CLI not found")
	ErrNotLoggedIn  = errors.New("claude CLI is not logged in")
	ErrTimeout      = errors.New("claude run timed out")
)

const tailSize = 64 << 10

// WriteMCPConfig writes the MCP server config to dir/mcp.json with mode 0600,
// so the bearer token never appears in argv. It returns the file path.
func WriteMCPConfig(dir, url, token string) (string, error) {
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"refinery": map[string]any{
		"type":    "http",
		"url":     url,
		"headers": map[string]string{"Authorization": "Bearer " + token},
	}}})
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(p, cfg, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// Args builds the CLI argument list. It is pure.
func (r *Runner) Args(req Request) []string {
	deny := make([]string, 0, len(r.DenyReadPaths))
	for _, p := range r.DenyReadPaths {
		deny = append(deny, "Read("+p+")")
	}
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{"deny": deny}})

	args := []string{
		"-p", // the prompt itself goes on stdin, never argv (no flag injection)
		"--output-format", "stream-json",
		"--verbose",
		"--permission-mode", "dontAsk",
		"--settings", string(settings),
		"--setting-sources", "",
	}
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	switch req.Mode {
	case ModeStructured:
		args = append(args, "--tools", "", "--strict-mcp-config")
		if len(req.JSONSchema) > 0 {
			args = append(args, "--json-schema", string(req.JSONSchema))
		}
	default:
		args = append(args,
			"--tools", "Read,Grep,Glob",
			"--mcp-config", r.MCPConfig,
			"--strict-mcp-config",
			"--allowedTools", "mcp__refinery__*",
		)
		for _, d := range req.AddDirs {
			args = append(args, "--add-dir", d)
		}
		if req.ResumeSession != "" {
			args = append(args, "--resume", req.ResumeSession)
		}
	}
	if req.AppendSystem != "" {
		flag := "--append-system-prompt"
		if req.Mode == ModeStructured {
			flag = "--system-prompt"
		}
		args = append(args, flag, req.AppendSystem)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	return args
}

// tailBuffer keeps the last tailSize bytes written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailSize {
		t.b = append([]byte(nil), t.b[len(t.b)-tailSize:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }

// Run executes the CLI and streams events. Cancelling ctx kills the process group.
func (r *Runner) Run(ctx context.Context, req Request, onEvent func(Event)) (Result, error) {
	if len(r.DenyReadPaths) == 0 {
		return Result{}, errors.New("claude runner: DenyReadPaths must not be empty")
	}
	if _, err := exec.LookPath(r.Bin); err != nil {
		return Result{}, fmt.Errorf("%w: %s", ErrNotInstalled, r.Bin)
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.Bin, r.Args(req)...)
	cmd.Dir = r.Dir
	// The prompt is passed on stdin, which then reaches EOF: an idle open
	// stdin would make the CLI wait 3s, and a prompt in argv could be parsed
	// as a flag.
	cmd.Stdin = strings.NewReader(req.Prompt)
	// A nil Env means the child inherits our environment.
	if r.Env != nil {
		cmd.Env = r.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	var stderr, stdoutTail tailBuffer
	cmd.Stderr = &stderr
	// exec owns the stdout copy goroutine, so WaitDelay can force-close it
	// even if an orphaned grandchild keeps the write end open.
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return Result{}, fmt.Errorf("%w: %s", ErrNotInstalled, r.Bin)
		}
		return Result{}, fmt.Errorf("start %s: %w", r.Bin, err)
	}
	waitCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		pw.CloseWithError(io.EOF)
		waitCh <- err
	}()

	// onEvent runs inline here and must not block.
	p := &parser{onEvent: onEvent}
	br := bufio.NewReader(pr)
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			_, _ = stdoutTail.Write(line)
			p.feed(bytes.TrimSpace(line))
		}
		if rerr != nil {
			break
		}
	}
	waitErr := <-waitCh

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{}, fmt.Errorf("%w after %s", ErrTimeout, timeout)
	}
	if ctx.Err() != nil {
		return Result{}, fmt.Errorf("claude run cancelled: %w", ctx.Err())
	}
	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return Result{}, fmt.Errorf("claude run: %w", waitErr)
		}
	}

	const loginMsg = "Not logged in"
	if exitCode != 0 {
		if p.sawResult {
			if p.result.IsError && (strings.Contains(p.result.Result, loginMsg) || p.authFailed) {
				return Result{}, ErrNotLoggedIn
			}
		} else if strings.Contains(stdoutTail.String(), loginMsg) || strings.Contains(stderr.String(), loginMsg) {
			return Result{}, ErrNotLoggedIn
		}
	}
	if p.sawResult && p.result.IsError {
		return Result{}, fmt.Errorf("claude error: %s", p.result.Result)
	}
	if exitCode != 0 {
		return Result{}, fmt.Errorf("claude exited with code %d: %s", exitCode, strings.TrimSpace(stderr.String()))
	}

	if !p.sawResult {
		return Result{}, errors.New("claude produced no result")
	}
	res := Result{SessionID: p.sessionID, Text: p.result.Result, Structured: p.structured()}
	if p.result.SessionID != "" {
		res.SessionID = p.result.SessionID
	}
	return res, nil
}
