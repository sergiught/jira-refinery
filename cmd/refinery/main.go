// Command refinery is a local web UI over JIRA Cloud.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/config"
	"github.com/sergiught/jira-refinery/internal/credentials"
	"github.com/sergiught/jira-refinery/internal/events"
	"github.com/sergiught/jira-refinery/internal/folders"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/mcpserver"
	"github.com/sergiught/jira-refinery/internal/store"
	"github.com/sergiught/jira-refinery/internal/web"
)

func main() {
	os.Exit(run())
}

// resolveHome returns the user's home directory with symlinks resolved.
func resolveHome() string {
	home, _ := os.UserHomeDir()
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	return home
}

// protectedDirs lists the config and data directories, raw and
// symlink-resolved, that Claude must never be given.
func protectedDirs(cfgPath, storePath string) []string {
	var protected []string
	for _, p := range []string{cfgPath, storePath} {
		if p == "" {
			continue
		}
		dir := filepath.Dir(p)
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		protected = append(protected, dir)
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			protected = append(protected, r)
		}
	}
	return protected
}

// launchFolder returns wd as a validated code folder for this run, or "" and
// a note saying why it is not used. Starting anywhere is allowed.
func launchFolder(wd, home string, protected []string) (string, string) {
	p, err := folders.Validate(wd, home, protected)
	if err != nil {
		reason := strings.TrimPrefix(err.Error(), folders.ErrNotAllowed.Error()+": ")
		return "", fmt.Sprintf("refinery: not using %s as a code folder: %s", wd, reason)
	}
	return p, ""
}

func fail(format string, a ...any) int {
	fmt.Fprintf(os.Stderr, "refinery: "+format+"\n", a...)
	return 1
}

func run() int {
	port := flag.Int("port", 0, "port to listen on (0 = random)")
	noOpen := flag.Bool("no-open", false, "do not open the browser")
	cfgFlag := flag.String("config", "", "path to config file")
	flag.Parse()

	cfgPath := *cfgFlag
	if cfgPath == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return fail("%v", err)
		}
		cfgPath = p
	}
	cfg, err := config.Load(cfgPath)
	if errors.Is(err, config.ErrNotFound) {
		if err := config.WriteTemplate(cfgPath); err != nil {
			return fail("cannot create config: %v", err)
		}
		fmt.Printf("Created %s — fill it in and re-run.\n", cfgPath)
		return 1
	}
	if err != nil {
		return fail("%v", err)
	}

	creds, _, err := credentials.Resolve(cfg.Site())
	if err != nil {
		return fail("%v", err)
	}

	jc := jira.New(cfg.JiraURL, creds.Email, creds.Token, nil)
	startCtx, cancelStart := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelStart()
	if err := jc.Myself(startCtx); err != nil {
		if errors.Is(err, jira.ErrUnauthorized) {
			return fail("JIRA rejected the credentials for %s: %v", cfg.Site(), err)
		}
		return fail("cannot reach JIRA at %s: %v", cfg.JiraURL, err)
	}
	sf, err := jc.ResolveSizeField(startCtx, cfg.SizeField)
	if err != nil {
		return fail("cannot resolve size_field %q from %s: %v", cfg.SizeField, cfgPath, err)
	}
	jc.SetSizeField(sf)

	storePath, err := store.DefaultPath()
	if err != nil {
		return fail("%v", err)
	}
	st, err := store.Open(storePath)
	if err != nil {
		return fail("cannot open store %s: %v", storePath, err)
	}

	// Bind first: the MCP URL needs the real port.
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(*port))
	if err != nil {
		st.Close()
		return fail("cannot listen: %v", err)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port

	uiToken, err := randToken()
	if err != nil {
		st.Close()
		return fail("%v", err)
	}
	mcpToken, err := randToken()
	if err != nil {
		st.Close()
		return fail("%v", err)
	}

	home, _ := os.UserHomeDir()
	resolvedHome := resolveHome()
	protected := protectedDirs(cfgPath, storePath)
	var folder string
	if wd, err := os.Getwd(); err != nil {
		fmt.Fprintf(os.Stderr, "refinery: not using working directory as a code folder: %v\n", err)
	} else {
		var note string
		folder, note = launchFolder(wd, resolvedHome, protected)
		if note != "" {
			fmt.Fprintln(os.Stderr, note)
		}
	}
	// Fixed, empty working directory for Claude; inside the data dir, which
	// is already covered by the read deny.
	workspace := filepath.Join(filepath.Dir(storePath), "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		st.Close()
		ln.Close()
		return fail("cannot create workspace %s: %v", workspace, err)
	}
	hub := events.NewHub()
	svc := app.New(jc, st, hub, app.Folders{Launch: folder, Workspace: workspace, Home: resolvedHome, Protected: protected})
	rt, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "refinery-")
	if err != nil {
		st.Close()
		ln.Close()
		return fail("cannot create runtime dir: %v", err)
	}
	defer os.RemoveAll(rt)
	mcpConfig, err := claude.WriteMCPConfig(rt, fmt.Sprintf("http://127.0.0.1:%d/mcp", actualPort), mcpToken)
	if err != nil {
		st.Close()
		ln.Close()
		return fail("cannot write MCP config: %v", err)
	}
	svc.SetRunner(&claude.Runner{
		Bin:           cfg.ClaudeBin,
		Dir:           workspace,
		Model:         cfg.ClaudeModel,
		MCPConfig:     mcpConfig,
		DenyReadPaths: denyReadPaths(cfgPath, storePath, home),
		Env:           childEnv(os.Environ(), creds.Token),
	})

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv := &http.Server{
		Handler:           web.NewServer(svc, hub, uiToken, mcpserver.Handler(svc, mcpToken)),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	url := fmt.Sprintf("http://127.0.0.1:%d/?key=%s", actualPort, uiToken)
	fmt.Printf("refinery: %s\n", url)
	if !*noOpen {
		if err := openBrowser(url); err != nil {
			log.Printf("could not open browser: %v", err)
		}
	}

	go func() {
		id := pickBoard(st, cfg.DefaultBoard)
		if id == 0 {
			return
		}
		if err := svc.OpenBoard(baseCtx, id); err != nil {
			log.Printf("open board %d: %v", id, err)
		}
	}()

	code := 0
	select {
	case <-sigCtx.Done():
	case err := <-serveErr:
		log.Printf("server stopped: %v", err)
		code = 1
	}

	cancelBase() // SSE handlers exit
	svc.Close()  // cancels Claude runs
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("shutdown: %v", err)
		srv.Close()
	}
	if err := st.Close(); err != nil {
		log.Printf("close store: %v", err)
	}
	return code
}

// pickBoard returns the last opened board, else the configured default, else 0.
func pickBoard(st *store.Store, def int) int {
	if v, err := st.Get("last_board"); err == nil {
		if id, err := strconv.Atoi(v); err == nil && id > 0 {
			return id
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		log.Printf("read last_board: %v", err)
	}
	return def
}

func randToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func openBrowser(url string) error {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "open"
	}
	return exec.Command(cmd, url).Start()
}

// denyReadPaths builds Read deny patterns for the config and data directories.
// The "//abs/**" form is required: a single-slash absolute path does not block.
func denyReadPaths(configPath, storePath, home string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, p := range []string{configPath, storePath} {
		dir := filepath.Dir(p)
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		dirs := []string{dir}
		// Also deny the symlink-resolved path; skip silently if it can't be resolved.
		if res, err := filepath.EvalSymlinks(dir); err == nil && res != dir {
			dirs = append(dirs, res)
		}
		for _, d := range dirs {
			add("/" + d + "/**")
			if home != "" {
				if rel, err := filepath.Rel(home, d); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") {
					add("~/" + filepath.ToSlash(rel) + "/**")
				}
			}
		}
	}
	// Usual secret locations under the home folder (raw and resolved forms).
	if home != "" {
		homes := []string{home}
		if res, err := filepath.EvalSymlinks(home); err == nil && res != home {
			homes = append(homes, res)
		}
		for _, h := range homes {
			for _, n := range []string{".ssh", ".aws", ".gnupg", ".config", ".kube", ".docker", ".password-store"} {
				add("/" + filepath.Join(h, n) + "/**")
			}
			for _, n := range []string{".netrc", ".claude/**", ".claude.json", ".git-credentials", ".npmrc", ".pypirc", ".local/share/keyrings/**", ".bash_history", ".zsh_history", ".histfile"} {
				add("/" + filepath.Join(h, n))
			}
		}
	}
	// The parent's /proc/<pid>/environ still holds the JIRA token.
	add("//proc/**")
	return out
}

// childEnv returns environ without the JIRA token variables and without any
// entry whose value equals the resolved token, so the claude child never sees it.
func childEnv(environ []string, token string) []string {
	out := make([]string, 0, len(environ))
	for _, e := range environ {
		name, val, _ := strings.Cut(e, "=")
		if name == "JIRA_API_TOKEN" || name == "JIRA_TOKEN" || name == "JIRA_EMAIL" || (token != "" && val == token) {
			continue
		}
		out = append(out, e)
	}
	return out
}
