// Package build exposes version information, set through ldflags or read from
// the Go build info.
package build

import (
	"fmt"
	"runtime/debug"
)

// Set via -X github.com/sergiught/jira-refinery/internal/build.<Name>=...
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info returns the version, commit and build date.
func Info() (version, commit, date string) {
	if Version != "dev" {
		return Version, Commit, Date
	}
	version, commit, date = "dev", Commit, Date
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		version = v
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			if commit == "" {
				commit = s.Value
				if len(commit) > 7 {
					commit = commit[:7]
				}
			}
		case "vcs.time":
			if date == "" {
				date = s.Value
			}
		}
	}
	return
}

// String formats the build info for display.
func String() string {
	v, c, d := Info()
	if c == "" && d == "" {
		return v
	}
	return fmt.Sprintf("%s (commit %s, built %s)", v, c, d)
}
