// Command refinery is a local web UI over JIRA Cloud.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/charmbracelet/log"

	"github.com/sergiught/jira-refinery/internal/folders"
	"github.com/sergiught/jira-refinery/internal/store"
)

func main() {
	os.Exit(execute())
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
		return "", fmt.Sprintf("not using %s as a code folder: %s", wd, reason)
	}
	return p, ""
}

// pickBoard returns the configured default board, else the last opened board, else 0.
func pickBoard(st *store.Store, def int) int {
	if def > 0 {
		return def
	}
	if v, err := st.Get("last_board"); err == nil {
		if id, err := strconv.Atoi(v); err == nil && id > 0 {
			return id
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		log.Warn("read last_board failed", "err", err)
	}
	return 0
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

// denyReadPaths builds Read deny patterns for the config, data and runtime
// directories and for secret-looking files anywhere in a code folder.
// The "//abs/**" form is required: a single-slash absolute path does not block.
func denyReadPaths(configPath, storePath, runtimeDir, home string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	addDir := func(dir string) {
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
	for _, p := range []string{configPath, storePath} {
		addDir(filepath.Dir(p))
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
	// The runtime dir holds mcp.json with the bearer token.
	addDir(runtimeDir)
	// "//" anchors at the filesystem root, so the globs cover --add-dir folders, not just cwd.
	for _, g := range []string{"//**/.env", "//**/.env.*", "//**/*.pem", "//**/*.key", "//**/id_rsa*", "//**/id_ed25519*", "//**/.git/config", "//**/.npmrc", "//**/.netrc", "//**/.pypirc"} {
		add(g)
	}
	return out
}

// childEnv returns environ without the JIRA token variables and without any
// entry whose value equals the resolved token, so the claude child never sees it.
func childEnv(environ []string, token string) []string {
	out := make([]string, 0, len(environ))
	for _, e := range environ {
		name, val, _ := strings.Cut(e, "=")
		if strings.HasPrefix(name, "JIRA_") || strings.HasPrefix(name, "ATLASSIAN_") || (token != "" && strings.Contains(val, token)) {
			continue
		}
		out = append(out, e)
	}
	return out
}
