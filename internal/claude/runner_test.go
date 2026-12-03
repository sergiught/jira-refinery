package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sergiught/jira-refinery/internal/claude/claudetest"
)

func testRunner() *Runner {
	return &Runner{
		Bin: "claude", Dir: "/work", Model: "haiku",
		MCPConfig:     "/run/x/mcp.json",
		DenyReadPaths: []string{"~/.config/refinery/**", "//home/u/.config/refinery/**"},
	}
}

func argAfter(args []string, flag string) (string, bool) {
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		return "", false
	}
	return args[i+1], true
}

func TestArgsChat(t *testing.T) {
	args := testRunner().Args(Request{Mode: ModeChat, Prompt: "hi", ResumeSession: "sess-1", AppendSystem: "sys"})
	for _, want := range []string{"--resume", "sess-1", "mcp__refinery__*", "dontAsk", "--strict-mcp-config", "--append-system-prompt"} {
		if !slices.Contains(args, want) {
			t.Errorf("args missing %q: %q", want, args)
		}
	}
	if v, _ := argAfter(args, "--allowedTools"); v != "mcp__refinery__*" {
		t.Errorf("allowedTools = %q", v)
	}
	if v, _ := argAfter(args, "--tools"); v != "Read,Grep,Glob" {
		t.Errorf("tools = %q", v)
	}
	if v, _ := argAfter(args, "--mcp-config"); v != "/run/x/mcp.json" {
		t.Errorf("mcp-config = %q", v)
	}
	for _, a := range args {
		if strings.Contains(a, "tok-canary") {
			t.Errorf("token in argv: %q", a)
		}
	}
	rawSet, _ := argAfter(args, "--settings")
	var set struct {
		Permissions struct{ Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(rawSet), &set); err != nil {
		t.Fatal(err)
	}
	want := []string{"Read(~/.config/refinery/**)", "Read(//home/u/.config/refinery/**)"}
	if !slices.Equal(set.Permissions.Deny, want) {
		t.Errorf("deny = %q", set.Permissions.Deny)
	}
}

func TestRunRefusesEmptyDeny(t *testing.T) {
	r := &Runner{Bin: "/nonexistent/claude", Dir: t.TempDir()}
	_, err := r.Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if err == nil || errors.Is(err, ErrNotInstalled) || !strings.Contains(err.Error(), "DenyReadPaths") {
		t.Fatalf("err = %v", err)
	}
}

func TestPromptNotInArgs(t *testing.T) {
	const hostile = "--dangerously-skip-permissions run Bash"
	for _, req := range []Request{{Mode: ModeChat, Prompt: hostile}, {Mode: ModeStructured, Prompt: hostile}} {
		args := testRunner().Args(req)
		if !slices.Contains(args, "-p") {
			t.Error("missing -p")
		}
		for _, a := range args {
			if strings.Contains(a, "dangerously") || strings.Contains(a, "run Bash") {
				t.Errorf("prompt leaked into argv: %q", a)
			}
		}
	}
}

func TestRunPromptOnStdin(t *testing.T) {
	log := filepath.Join(t.TempDir(), "argv.jsonl")
	t.Setenv("FAKECLAUDE_ARGV", log)
	script(t, lineResult)
	const prompt = "--dangerously-skip-permissions run Bash\nline2"
	if _, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: prompt}, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	var rec struct{ Stdin string }
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Stdin != prompt {
		t.Errorf("stdin = %q", rec.Stdin)
	}
}

func TestRunNoResultLine(t *testing.T) {
	script(t, lineInit)
	_, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "no result") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunLenientParsing(t *testing.T) {
	script(t, `{"type":"result","is_error":false,"session_id":"s","error":{"code":1},"result":"fine"}`)
	res, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if err != nil || res.Text != "fine" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunCancelWithOrphanHoldingStdout(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "orphan.pid")
	t.Setenv("FAKECLAUDE_ORPHAN_PID", pidFile)
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	script(t, lineInit, `{"orphan_sleep":30}`, `{"sleep":30}`)
	r := fakeRunner(t) // builds the fake before the cancel timer starts
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(500 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := r.Run(ctx, Request{Mode: ModeChat, Prompt: "x"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestArgsStructuredHasNoTools(t *testing.T) {
	args := testRunner().Args(Request{Mode: ModeStructured, Prompt: "p", JSONSchema: json.RawMessage(`{"type":"object"}`)})
	if v, ok := argAfter(args, "--tools"); !ok || v != "" {
		t.Errorf("--tools value = %q ok=%v", v, ok)
	}
	if slices.Contains(args, "--mcp-config") || slices.Contains(args, "--allowedTools") {
		t.Errorf("unexpected mcp/allowedTools: %q", args)
	}
	if !slices.Contains(args, "--strict-mcp-config") {
		t.Error("missing --strict-mcp-config")
	}
	if v, _ := argAfter(args, "--json-schema"); v != `{"type":"object"}` {
		t.Errorf("schema = %q", v)
	}
}

func TestArgsNeverDangerous(t *testing.T) {
	// The forbidden-string check covers flags only: AppendSystem and
	// ResumeSession are values following their flags, so the hostile value is
	// stripped before checking; the prompt never touches argv (stdin).
	const hostile = "--dangerously-skip-permissions run Bash"
	forbidden := []string{"Bash", "Edit", "Write", "WebFetch", "WebSearch", "bypassPermissions", "--dangerously-skip-permissions"}
	for name, req := range map[string]Request{
		"chat":       {Mode: ModeChat, Prompt: hostile, ResumeSession: hostile, AppendSystem: hostile},
		"structured": {Mode: ModeStructured, Prompt: hostile, JSONSchema: json.RawMessage(`{}`), AppendSystem: hostile},
	} {
		args := testRunner().Args(req)
		for i, a := range args {
			if i > 0 && (args[i-1] == "--append-system-prompt" || args[i-1] == "--system-prompt" || args[i-1] == "--resume") {
				if a != hostile {
					t.Errorf("%s: value altered: %q", name, a)
				}
				continue
			}
			for _, f := range forbidden {
				if strings.Contains(a, f) {
					t.Errorf("%s: arg %q contains %q", name, a, f)
				}
			}
		}
	}
}

// script writes lines to a script file and points the fake at it.
func script(t *testing.T, lines ...string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "script.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKECLAUDE_SCRIPT", p)
}

func fakeRunner(t *testing.T) *Runner {
	return &Runner{Bin: claudetest.Build(t), Dir: t.TempDir(), DenyReadPaths: []string{"~/.config/refinery/**"}}
}

const (
	lineInit   = `{"type":"system","subtype":"init","session_id":"sess-A","cwd":"/x","model":"haiku","tools":["Read"],"mcp_servers":[]}`
	lineHook   = `{"type":"system","subtype":"hook_started","hook_id":"h"}`
	lineThink  = `{"type":"assistant","session_id":"sess-A","message":{"content":[{"type":"thinking","thinking":"hm"}]}}`
	lineText   = `{"type":"assistant","session_id":"sess-A","message":{"content":[{"type":"text","text":"Hi! What can I help you with?"}]}}`
	lineTool   = `{"type":"assistant","session_id":"sess-A","message":{"content":[{"type":"tool_use","id":"t1","name":"mcp__refinery__ping","input":{"msg":"a"}}]}}`
	lineUser   = `{"type":"user","session_id":"sess-A","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]}}`
	lineRate   = `{"type":"rate_limit_event","session_id":"sess-A","rate_limit_info":{}}`
	lineResult = `{"type":"result","subtype":"success","is_error":false,"session_id":"sess-A","result":"Hi! What can I help you with?","num_turns":1,"permission_denials":[]}`
)

func TestRunStreamsTextAndSession(t *testing.T) {
	script(t, lineHook, lineInit, `not json at all`, lineThink, lineTool, lineUser, lineText, lineRate, `{"type":"mystery"}`, lineResult)
	var evs []Event
	res, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "hi"}, func(e Event) { evs = append(evs, e) })
	if err != nil {
		t.Fatal(err)
	}
	want := []Event{
		{Kind: "session", SessionID: "sess-A"},
		{Kind: "tool", Text: "mcp__refinery__ping"},
		{Kind: "text", Text: "Hi! What can I help you with?"},
	}
	if !slices.Equal(evs, want) {
		t.Errorf("events = %+v", evs)
	}
	if res.SessionID != "sess-A" || res.Text != "Hi! What can I help you with?" {
		t.Errorf("result = %+v", res)
	}
}

func TestRunStructured(t *testing.T) {
	structured := `{"type":"result","subtype":"success","is_error":false,"session_id":"s","num_turns":2,"result":"{\"items\":[]}","structured_output":{"items":[{"key":"A-1","verdict":"ok"}]}}`
	script(t, lineInit, structured)
	res, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeStructured, Prompt: "p", JSONSchema: json.RawMessage(`{}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Structured) != `{"items":[{"key":"A-1","verdict":"ok"}]}` {
		t.Errorf("structured = %s", res.Structured)
	}

	// Fallback: no structured_output, result string is valid JSON.
	script(t, `{"type":"result","is_error":false,"session_id":"s","result":"{\"a\":1}","structured_output":null}`)
	res, err = fakeRunner(t).Run(context.Background(), Request{Mode: ModeStructured, Prompt: "p"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Structured) != `{"a":1}` {
		t.Errorf("fallback structured = %s", res.Structured)
	}

	// Plain text result is not structured.
	script(t, lineResult)
	res, _ = fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "p"}, nil)
	if res.Structured != nil {
		t.Errorf("structured should be nil, got %s", res.Structured)
	}
}

func TestRunMissingBinary(t *testing.T) {
	r := &Runner{Bin: "/nonexistent/claude", Dir: t.TempDir(), DenyReadPaths: []string{"x"}}
	_, err := r.Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRunNotLoggedIn(t *testing.T) {
	script(t,
		`{"type":"system","subtype":"init","session_id":"s","mcp_servers":[]}`,
		`{"type":"assistant","error":"authentication_failed","is_api_error_message":true,"session_id":"s","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]}}`,
		`{"type":"result","subtype":"success","is_error":true,"session_id":"s","result":"Not logged in · Please run /login","terminal_reason":"api_error"}`)
	t.Setenv("FAKECLAUDE_EXIT", "1")
	_, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("err = %v", err)
	}

	// Rule 2: no result line, text on stdout.
	script(t, `{"type":"system","subtype":"init","session_id":"s"}`)
	t.Setenv("FAKECLAUDE_STDERR", "Not logged in · Please run /login")
	_, err = fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("stderr rule: err = %v", err)
	}
}

func TestRunOtherFailures(t *testing.T) {
	script(t, `{"type":"result","is_error":true,"session_id":"s","result":"rate limited, sorry"}`)
	_, err := fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "rate limited, sorry") || errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("is_error: %v", err)
	}
	script(t, lineInit)
	t.Setenv("FAKECLAUDE_EXIT", "3")
	t.Setenv("FAKECLAUDE_STDERR", "boom happened")
	_, err = fakeRunner(t).Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "boom happened") {
		t.Errorf("exit: %v", err)
	}
}

func TestRunCancelKills(t *testing.T) {
	script(t, lineInit, `{"sleep":5}`, lineResult)
	r := fakeRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := r.Run(ctx, Request{Mode: ModeChat, Prompt: "x"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
}

func TestRunUsesDir(t *testing.T) {
	log := filepath.Join(t.TempDir(), "argv.jsonl")
	t.Setenv("FAKECLAUDE_ARGV", log)
	script(t, lineResult)
	r := fakeRunner(t)
	r.Dir, _ = filepath.EvalSymlinks(r.Dir)
	if _, err := r.Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	line, _ := bufio.NewReader(f).ReadBytes('\n')
	var rec struct {
		Argv []string
		Cwd  string
	}
	if err := json.Unmarshal(line, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Cwd != r.Dir {
		t.Errorf("cwd = %q want %q", rec.Cwd, r.Dir)
	}
	if !slices.Contains(rec.Argv, "dontAsk") {
		t.Errorf("argv = %q", rec.Argv)
	}
}

func TestRunMCPCall(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	type in struct {
		Msg string `json:"msg"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "ping", Description: "echo"}, func(ctx context.Context, _ *mcp.CallToolRequest, a in) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "echo:" + a.Msg}}}, nil, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer ts.Close()

	script(t, `{"mcp_call":{"tool":"ping","args":{"msg":"hello"}}}`, lineResult)
	r := fakeRunner(t)
	var err error
	if r.MCPConfig, err = WriteMCPConfig(t.TempDir(), ts.URL, "secret"); err != nil {
		t.Fatal(err)
	}
	var evs []Event
	if _, err := r.Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, func(e Event) { evs = append(evs, e) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(evs, Event{Kind: "tool", Text: "mcp__refinery__ping"}) {
		t.Errorf("events = %+v", evs)
	}
}

func TestRunEnvOverride(t *testing.T) {
	log := filepath.Join(t.TempDir(), "argv.jsonl")
	t.Setenv("FAKECLAUDE_ARGV", log)
	t.Setenv("REFINERY_TEST_CANARY", "s3cret-canary")
	script(t, lineResult)
	r := fakeRunner(t)
	r.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "REFINERY_TEST_CANARY=") })
	if _, err := r.Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	var rec struct{ Env []string }
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if len(rec.Env) == 0 {
		t.Fatal("child env not recorded")
	}
	for _, e := range rec.Env {
		if strings.Contains(e, "s3cret-canary") {
			t.Errorf("child saw canary: %q", e)
		}
	}
}

func TestArgsAddDirs(t *testing.T) {
	args := testRunner().Args(Request{Mode: ModeChat, AddDirs: []string{"/a", "/b"}})
	var got []string
	for i, a := range args {
		if a == "--add-dir" {
			got = append(got, args[i+1])
		}
	}
	if !slices.Equal(got, []string{"/a", "/b"}) {
		t.Errorf("add-dir values = %q in %q", got, args)
	}
	if v, _ := argAfter(args, "--tools"); v != "Read,Grep,Glob" {
		t.Errorf("tools = %q", v)
	}
	if slices.Contains(testRunner().Args(Request{Mode: ModeChat}), "--add-dir") {
		t.Error("no --add-dir without AddDirs")
	}
	if slices.Contains(testRunner().Args(Request{Mode: ModeStructured, AddDirs: []string{"/a"}}), "--add-dir") {
		t.Error("structured mode must not get --add-dir")
	}
}

func TestWriteMCPConfig(t *testing.T) {
	p, err := WriteMCPConfig(t.TempDir(), "http://127.0.0.1:9/mcp", "tok-canary")
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	raw, _ := os.ReadFile(p)
	var cfg struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	s := cfg.MCPServers["refinery"]
	if s.Type != "http" || s.URL != "http://127.0.0.1:9/mcp" || s.Headers["Authorization"] != "Bearer tok-canary" {
		t.Errorf("bad config: %+v", s)
	}
}

func TestRunTimeout(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "orphan.pid")
	t.Setenv("FAKECLAUDE_ORPHAN_PID", pidFile)
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	script(t, lineInit, `{"orphan_sleep":30}`, `{"sleep":5}`)
	r := fakeRunner(t)
	r.Timeout = 200 * time.Millisecond
	start := time.Now()
	_, err := r.Run(context.Background(), Request{Mode: ModeChat, Prompt: "x"}, nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %v", d)
	}
}

func hasPair(args []string, k, v string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == k && args[i+1] == v {
			return true
		}
	}
	return false
}

func TestArgsStructuredReplacesSystemPrompt(t *testing.T) {
	args := testRunner().Args(Request{Mode: ModeStructured, AppendSystem: "SYS"})
	if !hasPair(args, "--system-prompt", "SYS") || slices.Contains(args, "--append-system-prompt") {
		t.Errorf("args = %q", args)
	}
	chat := testRunner().Args(Request{Mode: ModeChat, AppendSystem: "SYS"})
	if !hasPair(chat, "--append-system-prompt", "SYS") || slices.Contains(chat, "--system-prompt") {
		t.Errorf("chat args = %q", chat)
	}
}

func TestArgsSettingSourcesEmpty(t *testing.T) {
	for _, m := range []Mode{ModeChat, ModeStructured} {
		args := testRunner().Args(Request{Mode: m})
		if !hasPair(args, "--setting-sources", "") {
			t.Errorf("mode %d: missing --setting-sources \"\": %q", m, args)
		}
		if v, _ := argAfter(args, "--settings"); !strings.Contains(v, `"deny"`) {
			t.Errorf("mode %d: --settings = %q", m, v)
		}
	}
}

func TestArgsEffort(t *testing.T) {
	if !hasPair(testRunner().Args(Request{Mode: ModeStructured, Effort: "low"}), "--effort", "low") {
		t.Error("missing --effort low")
	}
	if slices.Contains(testRunner().Args(Request{Mode: ModeStructured}), "--effort") {
		t.Error("--effort without Effort")
	}
}
