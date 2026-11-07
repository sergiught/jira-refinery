package web

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sergiught/jira-refinery/internal/folders"
)

type fsDir struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// fsDirs lists the sub-folders of a folder inside the home folder, for the
// folder browser. Hidden folders, files and symlinks are skipped. allowed and
// reason say whether the listed folder itself may be used as a code folder.
func (s *server) fsDirs(w http.ResponseWriter, r *http.Request) (int, any, error) {
	home, err := filepath.EvalSymlinks(s.svc.Home())
	if err != nil || s.svc.Home() == "" {
		return 0, nil, badRequestError{"no home folder"}
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = home
	}
	if !filepath.IsAbs(raw) {
		return 0, nil, badRequestError{"path must be absolute"}
	}
	p, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil {
		return 0, nil, badRequestError{"folder does not exist"}
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return 0, nil, badRequestError{"not inside your home folder"}
	}
	if rel != "." {
		for _, el := range strings.Split(rel, string(filepath.Separator)) {
			if strings.HasPrefix(el, ".") {
				return 0, nil, badRequestError{"hidden folder"}
			}
		}
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return 0, nil, badRequestError{"cannot read folder"}
	}
	dirs := []fsDir{}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") { // IsDir is false for symlinks
			dirs = append(dirs, fsDir{e.Name(), filepath.Join(p, e.Name())})
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name < dirs[j].Name })
	out := map[string]any{"path": p, "allowed": true, "reason": "", "dirs": dirs}
	if _, err := s.svc.ValidateFolder(p); err != nil {
		out["allowed"] = false
		out["reason"] = reasonOf(err)
	}
	return 200, out, nil
}

// reasonOf is the short human reason inside a folders.ErrNotAllowed error.
func reasonOf(err error) string {
	return strings.TrimPrefix(err.Error(), folders.ErrNotAllowed.Error()+": ")
}
