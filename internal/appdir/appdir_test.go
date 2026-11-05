package appdir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirMovesLegacyFolder(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "tl-jira-view"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "tl-jira-view", "state.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := Dir(base)
	if err != nil || dir != filepath.Join(base, "refinery") {
		t.Fatalf("Dir = %q, %v", dir, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "state.db")); err != nil || string(b) != "x" {
		t.Fatalf("data not moved: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(base, "tl-jira-view")); !os.IsNotExist(err) {
		t.Fatalf("legacy folder still there: %v", err)
	}
}

func TestDirKeepsExistingNewFolder(t *testing.T) {
	base := t.TempDir()
	for _, n := range []string{"tl-jira-view", "refinery"} {
		if err := os.MkdirAll(filepath.Join(base, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Dir(base); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "tl-jira-view")); err != nil {
		t.Fatalf("legacy folder must be left alone when the new one exists: %v", err)
	}
}

func TestDirFresh(t *testing.T) {
	base := t.TempDir()
	dir, err := Dir(base)
	if err != nil || dir != filepath.Join(base, "refinery") {
		t.Fatalf("Dir = %q, %v", dir, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("Dir must not create the folder")
	}
}
