// Package folders validates folders the user offers as code context for
// Claude, and finds folder-like tokens in chat messages.
package folders

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrMissing means the path does not exist or is not a directory.
	ErrMissing = errors.New("folder does not exist")
	// ErrNotAllowed means the folder exists but must not be given to Claude.
	ErrNotAllowed = errors.New("folder not allowed")
)

// ReasonOutsideHome is the ErrNotAllowed reason for folders outside home.
const ReasonOutsideHome = "not inside your home folder"

func notAllowed(reason string) error { return fmt.Errorf("%w: %s", ErrNotAllowed, reason) }

// within reports whether p is equal to or inside dir (both clean).
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Unsafe reports whether wd is a folder Claude must not be given: the
// filesystem root, the home directory, or an ancestor of (or equal to) a
// protected directory such as the config or data dir.
func Unsafe(wd, home string, protected []string) bool {
	wd = filepath.Clean(wd)
	if wd == string(filepath.Separator) || (home != "" && wd == filepath.Clean(home)) {
		return true
	}
	for _, p := range protected {
		if within(wd, filepath.Clean(p)) {
			return true
		}
	}
	return false
}

// Validate checks that raw names an existing folder that may be given to
// Claude and returns its clean, symlink-resolved path.
func Validate(raw, home string, protected []string) (string, error) {
	p := strings.TrimSpace(raw)
	if strings.HasPrefix(p, "file://") {
		u, err := url.Parse(p)
		if err != nil {
			return "", ErrMissing
		}
		p = u.Path
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" {
			return "", ErrMissing
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		return "", ErrMissing
	}
	r, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", ErrMissing
	}
	if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
		return "", ErrMissing
	}
	h := filepath.Clean(home)
	if home != "" {
		if rh, err := filepath.EvalSymlinks(h); err == nil {
			h = rh
		}
	}
	if home != "" && r == h {
		return "", notAllowed("your whole home folder")
	}
	if home == "" || !within(h, r) {
		return "", notAllowed(ReasonOutsideHome)
	}
	rel, _ := filepath.Rel(h, r)
	for _, el := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(el, ".") {
			return "", notAllowed("hidden folder")
		}
	}
	for _, pr := range protected {
		pr = filepath.Clean(pr)
		if within(pr, r) || within(r, pr) {
			return "", notAllowed("contains tl-jira-view's own data")
		}
	}
	return r, nil
}

// FindPaths returns the path-like tokens of msg, de-duplicated, in order.
func FindPaths(msg string) []string {
	var out []string
	seen := map[string]bool{}
	isSep := func(r rune) bool { return strings.ContainsRune("\"'`<>()[]{}", r) }
	for _, w := range strings.Fields(msg) {
		for _, tok := range strings.FieldsFunc(w, isSep) {
			// A token may start only at the start of a whitespace-separated word
			// or after a delimiter; FieldsFunc gives exactly those pieces.
			tok = strings.TrimRight(tok, ".,;:!?")
			if tok == "" {
				continue
			}
			if (tok != "/" && strings.HasPrefix(tok, "/")) || strings.HasPrefix(tok, "~/") || strings.HasPrefix(tok, "file://") {
				if !seen[tok] {
					seen[tok] = true
					out = append(out, tok)
				}
			}
		}
	}
	return out
}
