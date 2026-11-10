package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/sergiught/jira-refinery/internal/build"
)

type startupInfo struct {
	Version string
	Addr    string
	ShowKey bool
}

// startupAddr returns the address to show and whether it carries the sign-in
// key. The key is shown only when the browser was not opened for the user.
func startupAddr(port int, token string, opened bool) (addr string, showKey bool) {
	if opened {
		return fmt.Sprintf("http://127.0.0.1:%d/", port), false
	}
	return fmt.Sprintf("http://127.0.0.1:%d/?key=%s", port, token), true
}

// writeStartup prints the startup block. Styling follows the writer's color
// profile, so a non-terminal writer gets plain text.
func writeStartup(w io.Writer, s startupInfo) {
	r := lipgloss.NewRenderer(w)
	title := r.NewStyle().Bold(true)
	dim := r.NewStyle().Faint(true)
	_, _ = fmt.Fprintf(w, "\n  %s %s\n", title.Render("refinery"), dim.Render(s.Version))
	_, _ = fmt.Fprintf(w, "  %s\n", s.Addr)
	if s.ShowKey {
		_, _ = fmt.Fprintf(w, "  %s\n", dim.Render("This link signs you in — don't share it."))
	}
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", dim.Render("Press Ctrl-C to stop."))
}

// shortVersion is the release version, or the short commit for dev builds.
func shortVersion() string {
	v, commit, _ := build.Info()
	if v == "" || v == "dev" || strings.HasPrefix(v, "v0.0.0-") {
		if len(commit) > 7 {
			commit = commit[:7]
		}
		if commit != "" {
			return "dev " + commit
		}
		return "dev"
	}
	return v
}
