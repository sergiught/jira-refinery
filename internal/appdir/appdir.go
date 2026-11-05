// Package appdir names the app's config and data folders and moves the
// folders of the app's old name (tl-jira-view) over once.
package appdir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Name is the folder name under the XDG config and data bases.
const Name = "refinery"

const legacyName = "tl-jira-view"

// Dir returns base/Name. If that does not exist yet but base/tl-jira-view
// does, the old folder is renamed to the new one first, so existing config
// and data carry over.
func Dir(base string) (string, error) {
	dir := filepath.Join(base, Name)
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return dir, nil // already there (or unreadable: let the caller's open report it)
	}
	old := filepath.Join(base, legacyName)
	if fi, err := os.Lstat(old); err != nil || !fi.IsDir() {
		return dir, nil
	}
	if err := os.Rename(old, dir); err != nil {
		return "", err
	}
	return dir, nil
}
