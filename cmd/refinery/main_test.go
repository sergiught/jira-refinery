package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDenyReadPaths(t *testing.T) {
	tests := []struct {
		name             string
		cfg, store, home string
		want             []string
	}{
		{
			"xdg under home", "/home/u/.config/refinery/config.yaml", "/home/u/.local/share/refinery/state.db", "/home/u",
			[]string{"//home/u/.config/refinery/**", "~/.config/refinery/**", "//home/u/.local/share/refinery/**", "~/.local/share/refinery/**", "//home/u/.ssh/**", "//home/u/.aws/**", "//home/u/.gnupg/**", "//home/u/.config/**", "//home/u/.kube/**", "//home/u/.docker/**", "//home/u/.password-store/**", "//home/u/.netrc", "//home/u/.claude/**", "//home/u/.claude.json", "//home/u/.git-credentials", "//home/u/.npmrc", "//home/u/.pypirc", "//home/u/.local/share/keyrings/**", "//home/u/.bash_history", "//home/u/.zsh_history", "//home/u/.histfile", "//proc/**"},
		},
		{
			"outside home", "/etc/refinery/config.yaml", "/var/lib/refinery/state.db", "/home/u",
			[]string{"//etc/refinery/**", "//var/lib/refinery/**", "//home/u/.ssh/**", "//home/u/.aws/**", "//home/u/.gnupg/**", "//home/u/.config/**", "//home/u/.kube/**", "//home/u/.docker/**", "//home/u/.password-store/**", "//home/u/.netrc", "//home/u/.claude/**", "//home/u/.claude.json", "//home/u/.git-credentials", "//home/u/.npmrc", "//home/u/.pypirc", "//home/u/.local/share/keyrings/**", "//home/u/.bash_history", "//home/u/.zsh_history", "//home/u/.histfile", "//proc/**"},
		},
		{
			"same dir", "/home/u/x/config.yaml", "/home/u/x/state.db", "/home/u",
			[]string{"//home/u/x/**", "~/x/**", "//home/u/.ssh/**", "//home/u/.aws/**", "//home/u/.gnupg/**", "//home/u/.config/**", "//home/u/.kube/**", "//home/u/.docker/**", "//home/u/.password-store/**", "//home/u/.netrc", "//home/u/.claude/**", "//home/u/.claude.json", "//home/u/.git-credentials", "//home/u/.npmrc", "//home/u/.pypirc", "//home/u/.local/share/keyrings/**", "//home/u/.bash_history", "//home/u/.zsh_history", "//home/u/.histfile", "//proc/**"},
		},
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
	want := []string{"/" + link + "/**", "~/link/**", "/" + real + "/**", "~/real/**"}
	for _, n := range []string{".ssh", ".aws", ".gnupg", ".config", ".kube", ".docker", ".password-store"} {
		want = append(want, "/"+tmp+"/"+n+"/**")
	}
	want = append(want, "/"+tmp+"/.netrc")
	for _, n := range []string{".claude/**", ".claude.json", ".git-credentials", ".npmrc", ".pypirc", ".local/share/keyrings/**", ".bash_history", ".zsh_history", ".histfile"} {
		want = append(want, "/"+tmp+"/"+n)
	}
	want = append(want, "//proc/**")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestChildEnv(t *testing.T) {
	const tok = "s3cret-canary"
	environ := []string{"PATH=/bin", "JIRA_API_TOKEN=" + tok, "JIRA_TOKEN=other", "JIRA_EMAIL=canary@example.test", "FOO=" + tok, "HOME=/h", "EMPTY=", "JIRA_PAT=x", "ATLASSIAN_TOKEN=y", "BAR=Basic " + tok + "xyz"}
	got := childEnv(environ, tok)
	want := []string{"PATH=/bin", "HOME=/h", "EMPTY="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	got = childEnv(environ, "")
	want = []string{"PATH=/bin", "FOO=" + tok, "HOME=/h", "EMPTY=", "BAR=Basic " + tok + "xyz"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("empty token: got %v want %v", got, want)
	}
}

func TestLaunchFolder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "proj")
	data := filepath.Join(home, "data")
	for _, d := range []string{proj, data} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	protected := []string{data}

	if got, note := launchFolder(proj, home, protected); got != proj || note != "" {
		t.Fatalf("project: got %q, %q", got, note)
	}
	for name, wd := range map[string]string{"home": home, "data dir": data, "root": "/"} {
		got, note := launchFolder(wd, home, protected)
		if got != "" || !strings.HasPrefix(note, "refinery: not using "+wd+" as a code folder: ") {
			t.Fatalf("%s: got %q, %q", name, got, note)
		}
	}
}
