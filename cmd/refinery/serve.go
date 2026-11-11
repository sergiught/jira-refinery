package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/app"
	"github.com/sergiught/jira-refinery/internal/claude"
	"github.com/sergiught/jira-refinery/internal/config"
	"github.com/sergiught/jira-refinery/internal/credentials"
	"github.com/sergiught/jira-refinery/internal/events"
	"github.com/sergiught/jira-refinery/internal/jira"
	"github.com/sergiught/jira-refinery/internal/mcpserver"
	"github.com/sergiught/jira-refinery/internal/store"
	"github.com/sergiught/jira-refinery/internal/web"
)

func serve(ctx context.Context, configPath string, port int, noOpen bool) error {
	cfgPath := configPath
	if cfgPath == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return err
		}
		cfgPath = p
	}
	cfg, cfgErr := loadConfig(cfgPath)
	var (
		creds   credentials.Creds
		src     credentials.Sources
		credErr error
	)
	if cfgErr == nil {
		creds, src, credErr = credentials.Resolve(cfg.Site())
	}
	if needsSetup(cfgErr, credErr) {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return setupRequiredError(cfgErr, credErr)
		}
		_, _ = fmt.Fprintln(os.Stderr, "No JIRA setup found; starting setup.")
		var err error
		if cfg, err = runSetup(ctx, cfgPath, os.Stdin, os.Stdout, os.Stderr); err != nil {
			return err
		}
		creds, src, credErr = credentials.Resolve(cfg.Site())
	} else if cfgErr != nil {
		return cfgErr
	}
	if credErr != nil {
		return fmt.Errorf("%v", credErr)
	}

	jc := jira.New(cfg.JiraURL, creds.Email, creds.Token, nil)
	startCtx, cancelStart := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelStart()
	if err := jc.Myself(startCtx); err != nil {
		if errors.Is(err, jira.ErrUnauthorized) {
			return fmt.Errorf("JIRA rejected the credentials for %s (email from %s, token from %s); run \"refinery auth login\" or fix JIRA_EMAIL / JIRA_API_TOKEN: %v", cfg.Site(), src.Email, src.Token, err)
		}
		return fmt.Errorf("cannot reach JIRA at %s: %v", cfg.JiraURL, err)
	}
	sf, err := jc.ResolveSizeField(startCtx, cfg.SizeField)
	if err != nil {
		return fmt.Errorf("cannot resolve size_field %q from %s: %v", cfg.SizeField, cfgPath, err)
	}
	jc.SetSizeField(sf)

	storePath, err := store.DefaultPath()
	if err != nil {
		return fmt.Errorf("%v", err)
	}
	st, err := store.Open(storePath)
	if err != nil {
		return fmt.Errorf("cannot open store %s: %v", storePath, err)
	}

	// Bind first: the MCP URL needs the real port.
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		_ = st.Close()
		return fmt.Errorf("cannot listen: %v", err)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port

	uiToken, err := randToken()
	if err != nil {
		_ = st.Close()
		return fmt.Errorf("%v", err)
	}
	mcpToken, err := randToken()
	if err != nil {
		_ = st.Close()
		return fmt.Errorf("%v", err)
	}

	home, _ := os.UserHomeDir()
	resolvedHome := resolveHome()
	protected := protectedDirs(cfgPath, storePath)
	var folder string
	if wd, err := os.Getwd(); err != nil {
		log.Warn("not using working directory as a code folder", "err", err)
	} else {
		var note string
		folder, note = launchFolder(wd, resolvedHome, protected)
		if note != "" {
			log.Warn(note)
		}
	}
	// Fixed, empty working directory for Claude; inside the data dir, which
	// is already covered by the read deny.
	workspace := filepath.Join(filepath.Dir(storePath), "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		_ = st.Close()
		_ = ln.Close()
		return fmt.Errorf("cannot create workspace %s: %v", workspace, err)
	}
	hub := events.NewHub()
	svc := app.New(jc, st, hub, app.Folders{Launch: folder, Workspace: workspace, Home: resolvedHome, Protected: protected})
	rt, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "refinery-")
	if err != nil && os.Getenv("XDG_RUNTIME_DIR") != "" {
		rt, err = os.MkdirTemp("", "refinery-")
	}
	if err != nil {
		_ = st.Close()
		_ = ln.Close()
		return fmt.Errorf("cannot create runtime dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(rt) }()
	mcpConfig, err := claude.WriteMCPConfig(rt, fmt.Sprintf("http://127.0.0.1:%d/mcp", actualPort), mcpToken)
	if err != nil {
		_ = st.Close()
		_ = ln.Close()
		return fmt.Errorf("cannot write MCP config: %v", err)
	}
	svc.SetRunner(&claude.Runner{
		Bin:           cfg.ClaudeBin,
		Dir:           workspace,
		Model:         cfg.ClaudeModel,
		MCPConfig:     mcpConfig,
		DenyReadPaths: denyReadPaths(cfgPath, storePath, rt, home),
		Env:           childEnv(os.Environ(), creds.Token),
	})

	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv := &http.Server{
		Handler:           web.NewServer(svc, hub, uiToken, actualPort, mcpserver.Handler(svc, mcpToken)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	opened := false
	if !noOpen {
		if err := openBrowser(fmt.Sprintf("http://127.0.0.1:%d/?key=%s", actualPort, uiToken)); err != nil {
			log.Warn("could not open browser", "err", err)
		} else {
			opened = true
		}
	}
	addr, showKey := startupAddr(actualPort, uiToken, opened)
	writeStartup(os.Stdout, startupInfo{Version: shortVersion(), Addr: addr, ShowKey: showKey})

	// Marked busy before the goroutine starts, so the UI's first /api/loading
	// can never land before the load is counted.
	loaded := svc.Busy()
	go func() {
		defer loaded()
		id := pickBoard(st, cfg.DefaultBoard)
		if id == 0 {
			return
		}
		if err := svc.OpenBoard(baseCtx, id); err != nil {
			log.Error("open board failed", "board", id, "err", err)
			return
		}
		epics, _ := svc.Epics()
		log.Info("board loaded", "board", id, "epics", len(epics))
	}()

	var serr error
	select {
	case <-sigCtx.Done():
	case err := <-serveErr:
		serr = fmt.Errorf("server stopped: %w", err)
	}

	log.Info("shutting down")
	cancelBase() // SSE handlers exit
	svc.Close()  // cancels Claude runs
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Error("shutdown failed", "err", err)
		_ = srv.Close()
	}
	if err := st.Close(); err != nil {
		log.Error("close store failed", "err", err)
	}
	return serr
}

// needsSetup reports whether guided setup should run: the config is missing or
// incomplete, or no credentials are saved. An unavailable keyring does not count.
func needsSetup(cfgErr, credErr error) bool {
	return errors.Is(cfgErr, errConfigCreated) || errors.Is(cfgErr, config.ErrIncomplete) ||
		errors.Is(credErr, credentials.ErrMissing)
}

// setupRequiredError is what serve returns when setup is needed but stdin is
// not a terminal. Every case points the user to "refinery auth login".
func setupRequiredError(cfgErr, credErr error) error {
	if errors.Is(cfgErr, config.ErrIncomplete) {
		return fmt.Errorf("%w; run \"refinery auth login\" to set up", cfgErr)
	}
	if cfgErr != nil {
		return cfgErr
	}
	return fmt.Errorf("%v", credErr)
}
