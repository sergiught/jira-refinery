package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDenyReadPaths(t *testing.T) {
	tests := []struct {
		name             string
		cfg, store, home string
		want             []string
	}{
		{"xdg under home", "/home/u/.config/tl-jira-view/config.yaml", "/home/u/.local/share/tl-jira-view/state.db", "/home/u",
			[]string{"//home/u/.config/tl-jira-view/**", "~/.config/tl-jira-view/**", "//home/u/.local/share/tl-jira-view/**", "~/.local/share/tl-jira-view/**", "//proc/**"}},
		{"outside home", "/etc/tljv/config.yaml", "/var/lib/tljv/state.db", "/home/u",
			[]string{"//etc/tljv/**", "//var/lib/tljv/**", "//proc/**"}},
		{"same dir", "/home/u/x/config.yaml", "/home/u/x/state.db", "/home/u",
			[]string{"//home/u/x/**", "~/x/**", "//proc/**"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := denyReadPaths(tc.cfg, tc.store, tc.home)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestDenyReadPathsSymlink(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(tmp, "real")
	link := filepath.Join(tmp, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got := denyReadPaths(filepath.Join(link, "config.yaml"), filepath.Join(link, "state.db"), tmp)
	want := []string{"/" + link + "/**", "~/link/**", "/" + real + "/**", "~/real/**", "//proc/**"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestChildEnv(t *testing.T) {
	const tok = "s3cret-canary"
	environ := []string{"PATH=/bin", "JIRA_API_TOKEN=" + tok, "JIRA_TOKEN=other", "JIRA_EMAIL=canary@example.test", "FOO=" + tok, "HOME=/h", "EMPTY="}
	got := childEnv(environ, tok)
	want := []string{"PATH=/bin", "HOME=/h", "EMPTY="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	got = childEnv(environ, "")
	want = []string{"PATH=/bin", "FOO=" + tok, "HOME=/h", "EMPTY="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("empty token: got %v want %v", got, want)
	}
}
