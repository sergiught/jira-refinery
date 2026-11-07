package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sergiught/jira-refinery/internal/build"
)

func TestRootFlags(t *testing.T) {
	cmd := newRootCmd()
	for _, n := range []string{"port", "no-open"} {
		if cmd.Flags().Lookup(n) == nil {
			t.Errorf("missing local flag %q", n)
		}
	}
	if cmd.PersistentFlags().Lookup("config") == nil {
		t.Error("missing persistent flag config")
	}
}

func TestRootRejectsUnknownArgs(t *testing.T) {
	cmd := newRootCmd()
	cmd.SetArgs([]string{"bogus"})
	cmd.SetOut(os.Stderr)
	cmd.SetErr(os.Stderr)
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for unknown argument")
	}
}

func TestLoadConfigCreatesTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if _, err := loadConfig(path); !errors.Is(err, errConfigCreated) {
		t.Fatalf("first call: got %v, want errConfigCreated", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}
	cfg, err := loadConfig(path)
	if err == nil || !strings.Contains(err.Error(), "template placeholder") || cfg != nil {
		t.Fatalf("second call: cfg=%v err=%v", cfg, err)
	}
}

func TestRootVersionFlag(t *testing.T) {
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--version"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), build.String()) {
		t.Fatalf("output %q does not contain %q", out.String(), build.String())
	}
}

func TestVersionSubcommand(t *testing.T) {
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if want := "refinery " + build.String() + "\n"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}
