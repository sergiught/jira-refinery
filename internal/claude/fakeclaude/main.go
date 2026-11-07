// Command fakeclaude is a stand-in for the claude CLI used in tests.
//
// It replays the JSON lines of the file named by FAKECLAUDE_SCRIPT:
// ordinary lines go to stdout, {"sleep":N} sleeps N seconds and
// {"mcp_call":{"tool":T,"args":{...}}} performs a real MCP tool call using
// the --mcp-config found in argv. It exits with FAKECLAUDE_EXIT (default 0)
// and appends {argv,cwd,stdin,env} to FAKECLAUDE_ARGV when that is set.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	os.Exit(run())
}

func run() int {
	argv := os.Args[1:]
	if p := os.Getenv("FAKECLAUDE_ARGV"); p != "" {
		cwd, _ := os.Getwd()
		stdin, _ := io.ReadAll(os.Stdin)
		b, _ := json.Marshal(map[string]any{"argv": argv, "cwd": cwd, "stdin": string(stdin), "env": os.Environ()})
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
	exit := 0
	if s := os.Getenv("FAKECLAUDE_EXIT"); s != "" {
		exit, _ = strconv.Atoi(s)
	}
	if p := os.Getenv("FAKECLAUDE_SCRIPT"); p != "" {
		f, err := os.Open(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fakeclaude:", err)
			return 2
		}
		defer func() { _ = f.Close() }()
		r := bufio.NewReader(f)
		for {
			line, err := r.ReadBytes('\n')
			if t := strings.TrimSpace(string(line)); t != "" {
				if err := handle([]byte(t), argv); err != nil {
					fmt.Fprintln(os.Stderr, "fakeclaude:", err)
					return 2
				}
			}
			if err != nil {
				break
			}
		}
	}
	if s := os.Getenv("FAKECLAUDE_STDERR"); s != "" {
		fmt.Fprintln(os.Stderr, s)
	}
	return exit
}

func handle(line []byte, argv []string) error {
	var probe struct {
		Sleep   *float64 `json:"sleep"`
		Orphan  *int     `json:"orphan_sleep"`
		MCPCall *struct {
			Tool string         `json:"tool"`
			Args map[string]any `json:"args"`
		} `json:"mcp_call"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		// Not JSON: pass through verbatim (lets tests exercise junk lines).
		fmt.Printf("%s\n", line)
		return nil
	}
	switch {
	case probe.Sleep != nil:
		time.Sleep(time.Duration(*probe.Sleep * float64(time.Second)))
	case probe.Orphan != nil:
		// Grandchild in its own session that inherits our stdout and outlives
		// us. Its pid goes to FAKECLAUDE_ORPHAN_PID so tests can clean up.
		c := exec.Command("sleep", strconv.Itoa(*probe.Orphan))
		c.Stdout = os.Stdout
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			return err
		}
		if p := os.Getenv("FAKECLAUDE_ORPHAN_PID"); p != "" {
			_ = os.WriteFile(p, []byte(strconv.Itoa(c.Process.Pid)), 0o600)
		}
	case probe.MCPCall != nil:
		return mcpCall(argv, probe.MCPCall.Tool, probe.MCPCall.Args)
	default:
		fmt.Printf("%s\n", line)
	}
	return nil
}

type headerRT struct {
	h    map[string]string
	next http.RoundTripper
}

func (t headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range t.h {
		r.Header.Set(k, v)
	}
	return t.next.RoundTrip(r)
}

func mcpCall(argv []string, tool string, args map[string]any) error {
	var raw string
	for i, a := range argv {
		if a == "--mcp-config" && i+1 < len(argv) {
			raw = argv[i+1]
		}
	}
	if raw == "" {
		return fmt.Errorf("mcp_call without --mcp-config")
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		b, err := os.ReadFile(raw)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	var cfg struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return err
	}
	srv, ok := cfg.MCPServers["refinery"]
	if !ok {
		return fmt.Errorf("no refinery server in --mcp-config")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "fakeclaude", Version: "0"}, nil)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   srv.URL,
		HTTPClient: &http.Client{Transport: headerRT{h: srv.Headers, next: http.DefaultTransport}},
	}, nil)
	if err != nil {
		return fmt.Errorf("mcp connect: %w", err)
	}
	defer func() { _ = sess.Close() }()

	name := "mcp__refinery__" + tool
	id := "toolu_fake_" + tool
	emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": id, "name": name, "input": args},
	}}})
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return fmt.Errorf("mcp call %s: %w", tool, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	emit(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": text.String(), "is_error": res.IsError},
	}}})
	return nil
}

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Printf("%s\n", b)
}
