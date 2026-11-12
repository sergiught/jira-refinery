package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sergiught/jira-refinery/internal/store"
)

func TestDenyReadPaths(t *testing.T) {
	tests := []struct {
		name             string
		cfg, store, home string
		want             []string
	}{
		{
			"xdg under home", "/home/u/.config/refinery/config.yaml", "/home/u/.local/share/refinery/state.db", "/home/u",
			[]string{"//home/u/.config/refinery/**", "~/.config/refinery/**", "//home/u/.local/share/refinery/**", "~/.local/share/refinery/**", "//home/u/.ssh/**", "//home/u/.aws/**", "//home/u/.gnupg/**", "//home/u/.config/**", "//home/u/.kube/**", "//home/u/.docker/**", "//home/u/.password-store/**", "//home/u/.netrc", "//home/u/.claude/**", "//home/u/.claude.json", "//home/u/.git-credentials", "//home/u/.npmrc", "//home/u/.pypirc", "//home/u/.local/share/keyrings/**", "//home/u/.bash_history", "//home/u/.zsh_history", "//home/u/.histfile", "//proc/**", "//run/user/1/refinery-x/**", "//**/.env", "//**/.env.*", "//**/*.pem", "//**/*.key", "//**/id_rsa*", "//**/id_ed25519*", "//**/.git/config", "//**/.npmrc", "//**/.netrc", "//**/.pypirc"},
		},
		{
			"outside home", "/etc/refinery/config.yaml", "/var/lib/refinery/state.db", "/home/u",
			[]string{"//etc/refinery/**", "//var/lib/refinery/**", "//home/u/.ssh/**", "//home/u/.aws/**", "//home/u/.gnupg/**", "//home/u/.config/**", "//home/u/.kube/**", "//home/u/.docker/**", "//home/u/.password-store/**", "//home/u/.netrc", "//home/u/.claude/**", "//home/u/.claude.json", "//home/u/.git-credentials", "//home/u/.npmrc", "//home/u/.pypirc", "//home/u/.local/share/keyrings/**", "//home/u/.bash_history", "//home/u/.zsh_history", "//home/u/.histfile", "//proc/**", "//run/user/1/refinery-x/**", "//**/.env", "//**/.env.*", "//**/*.pem", "//**/*.key", "//**/id_rsa*", "//**/id_ed25519*", "//**/.git/config", "//**/.npmrc", "//**/.netrc", "//**/.pypirc"},
		},
		{
			"same dir", "/home/u/x/config.yaml", "/home/u/x/state.db", "/home/u",
			[]string{"//home/u/x/**", "~/x/**", "//home/u/.ssh/**", "//home/u/.aws/**", "//home/u/.gnupg/**", "//home/u/.config/**", "//home/u/.kube/**", "//home/u/.docker/**", "//home/u/.password-store/**", "//home/u/.netrc", "//home/u/.claude/**", "//home/u/.claude.json", "//home/u/.git-credentials", "//home/u/.npmrc", "//home/u/.pypirc", "//home/u/.local/share/keyrings/**", "//home/u/.bash_history", "//home/u/.zsh_history", "//home/u/.histfile", "//proc/**", "//run/user/1/refinery-x/**", "//**/.env", "//**/.env.*", "//**/*.pem", "//**/*.key", "//**/id_rsa*", "//**/id_ed25519*", "//**/.git/config", "//**/.npmrc", "//**/.netrc", "//**/.pypirc"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := denyReadPaths(tc.cfg, tc.store, "/run/user/1/refinery-x", tc.home)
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
	rt := filepath.Join(tmp, "rt")
	got := denyReadPaths(filepath.Join(link, "config.yaml"), filepath.Join(link, "state.db"), rt, tmp)
	want := []string{"/" + link + "/**", "~/link/**", "/" + real + "/**", "~/real/**"}
	for _, n := range []string{".ssh", ".aws", ".gnupg", ".config", ".kube", ".docker", ".password-store"} {
		want = append(want, "/"+tmp+"/"+n+"/**")
	}
	want = append(want, "/"+tmp+"/.netrc")
	for _, n := range []string{".claude/**", ".claude.json", ".git-credentials", ".npmrc", ".pypirc", ".local/share/keyrings/**", ".bash_history", ".zsh_history", ".histfile"} {
		want = append(want, "/"+tmp+"/"+n)
	}
	want = append(want, "//proc/**", "/"+rt+"/**", "~/rt/**")
	want = append(want, "//**/.env", "//**/.env.*", "//**/*.pem", "//**/*.key", "//**/id_rsa*", "//**/id_ed25519*", "//**/.git/config", "//**/.npmrc", "//**/.netrc", "//**/.pypirc")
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
		if got != "" || !strings.HasPrefix(note, "not using "+wd+" as a code folder: ") {
			t.Fatalf("%s: got %q, %q", name, got, note)
		}
	}
}

func TestDenyReadPathsRuntimeDirAndGlobs(t *testing.T) {
	home := t.TempDir()
	rt := filepath.Join(home, "run", "refinery-abc")
	got := denyReadPaths(filepath.Join(home, ".config/refinery/config.yaml"), filepath.Join(home, ".local/share/refinery/store.db"), rt, home)
	for _, want := range []string{"/" + rt + "/**", "~/run/refinery-abc/**", "//**/.env", "//**/.env.*", "//**/*.pem", "//**/*.key", "//**/id_rsa*", "//**/id_ed25519*", "//**/.git/config", "//**/.npmrc", "//**/.netrc", "//**/.pypirc"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	for _, g := range got {
		if strings.Contains(g, "**/") && !strings.HasPrefix(g, "//") && !strings.HasPrefix(g, "~/") {
			t.Errorf("glob %q is not anchored at the filesystem root, want //**/", g)
		}
	}
	if slices.Contains(got, "//**/.env*") {
		t.Error("over-broad .env* glob present")
	}
}

func TestPickBoard(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if got := pickBoard(st, 0); got != 0 {
		t.Errorf("nothing set: got %d, want 0", got)
	}
	if err := st.Set("last_board", "7"); err != nil {
		t.Fatal(err)
	}
	if got := pickBoard(st, 0); got != 7 {
		t.Errorf("default 0: got %d, want last_board 7", got)
	}
	if got := pickBoard(st, 3); got != 3 {
		t.Errorf("default set: got %d, want default 3", got)
	}
}
