// Package claudetest builds the fake claude binary for tests.
package claudetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var (
	once     sync.Once
	binPath  string
	errBuild error
	out      []byte
)

// Build compiles internal/claude/fakeclaude once per test process and returns
// the path of the resulting binary (named "claude"). The temp dir is never
// removed because it is shared by every test in the process.
func Build(t testing.TB) string {
	t.Helper()
	once.Do(func() {
		dir, err := os.MkdirTemp("", "fakeclaude-")
		if err != nil {
			errBuild = err
			return
		}
		binPath = filepath.Join(dir, "claude")
		cmd := exec.Command("go", "build", "-o", binPath, "github.com/sergiught/jira-refinery/internal/claude/fakeclaude")
		out, errBuild = cmd.CombinedOutput()
	})
	if errBuild != nil {
		t.Fatalf("build fakeclaude: %v\n%s", errBuild, out)
	}
	return binPath
}
