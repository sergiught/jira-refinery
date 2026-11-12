package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const fullYAML = `jira_url: https://acme.atlassian.net/
default_board: 42
size_field: customfield_10016
claude_bin: /usr/bin/claude
claude_model: sonnet
`

func TestLoadValid(t *testing.T) {
	c, err := Load(writeFile(t, fullYAML))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		JiraURL:      "https://acme.atlassian.net",
		DefaultBoard: 42,
		SizeField:    "customfield_10016",
		ClaudeBin:    "/usr/bin/claude",
		ClaudeModel:  "sonnet",
	}
	if *c != want {
		t.Fatalf("got %+v, want %+v", *c, want)
	}
}

func TestLoadDefaults(t *testing.T) {
	y := "jira_url: https://a.net\nsize_field: Story Points\n"
	c, err := Load(writeFile(t, y))
	if err != nil {
		t.Fatal(err)
	}
	if c.ClaudeBin != "claude" {
		t.Fatalf("ClaudeBin = %q", c.ClaudeBin)
	}
}

func TestValidateListsAllMissing(t *testing.T) {
	err := (&Config{}).Validate()
	if err == nil {
		t.Fatal("expected error")
	}
	for _, f := range []string{"jira_url", "size_field"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("error %q missing %q", err, f)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteTemplateMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if err := WriteTemplate(p); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
	first, _ := os.ReadFile(p)
	if !strings.Contains(string(first), "size_field:") {
		t.Fatal("template missing size_field:")
	}
	if err := WriteTemplate(p); err == nil {
		t.Fatal("second call should error")
	}
	second, _ := os.ReadFile(p)
	if string(first) != string(second) {
		t.Fatal("file changed")
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	p, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if p != "/x/cfg/refinery/config.yaml" {
		t.Fatalf("path = %q", p)
	}
}

func TestLoadRejectsLegacyKeys(t *testing.T) {
	for _, extra := range []string{"jira_token: abc", `jira_token: ""`, "jira_email: canary@example.test", "jira_token:", "jira_email:"} {
		y := "jira_url: https://a.net\nsize_field: Story Points\n" + extra + "\n"
		_, err := Load(writeFile(t, y))
		if err == nil {
			t.Fatalf("%q: expected error", extra)
		}
		msg := err.Error()
		if !strings.Contains(msg, "refinery auth login") {
			t.Errorf("%q: error %q lacks guidance", extra, msg)
		}
		if strings.Contains(msg, "abc") || strings.Contains(msg, "canary@example.test") {
			t.Errorf("%q: error leaks value: %q", extra, msg)
		}
	}
}

func TestValidateURLScheme(t *testing.T) {
	for _, u := range []string{"https://acme.atlassian.net", "http://127.0.0.1:7799", "http://localhost:7799", "http://[::1]:7799"} {
		if err := (&Config{JiraURL: u, SizeField: "x"}).Validate(); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"http://acme.atlassian.net", "acme.atlassian.net", "ftp://x"} {
		err := (&Config{JiraURL: u, SizeField: "x"}).Validate()
		if err == nil || !strings.Contains(err.Error(), "https://") {
			t.Errorf("%s: err = %v", u, err)
		}
	}
}

func TestSite(t *testing.T) {
	for in, want := range map[string]string{
		"https://Acme.Atlassian.net/":    "acme.atlassian.net",
		"https://acme.atlassian.net":     "acme.atlassian.net",
		"http://127.0.0.1:7799":          "127.0.0.1:7799",
		"https://acme.atlassian.net:443": "acme.atlassian.net",
		"http://127.0.0.1:80":            "127.0.0.1",
	} {
		if got := (&Config{JiraURL: in}).Site(); got != want {
			t.Errorf("Site(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTemplateHasNoCredentialKeys(t *testing.T) {
	if strings.Contains(template, "jira_email:") || strings.Contains(template, "jira_token:") {
		t.Fatal("template contains credential keys")
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteTemplate(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "template placeholder") {
		t.Fatalf("Load(template) err = %v, want template placeholder error", err)
	}
}

func TestValidateRejectsUserinfo(t *testing.T) {
	err := (&Config{JiraURL: "https://me:secret@acme.atlassian.net", SizeField: "x"}).Validate()
	if err == nil || !strings.Contains(err.Error(), "username or password") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks userinfo: %v", err)
	}
}

func TestParseSiteURL(t *testing.T) {
	good := map[string]string{
		"acme.atlassian.net":          "https://acme.atlassian.net",
		"  https://acme.example.com/": "https://acme.example.com",
		"http://localhost:8080":       "http://localhost:8080",
	}
	for in, want := range good {
		if got, err := ParseSiteURL(in); err != nil || got != want {
			t.Errorf("ParseSiteURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"http://example.com", "ftp://x", "", "  ", placeholderHost, "acme.atlassian.net/jira", "acme.atlassian.net?x=1", "acme.atlassian.net#f"} {
		if got, err := ParseSiteURL(in); err == nil {
			t.Errorf("ParseSiteURL(%q) = %q, want error", in, got)
		}
	}
}

func TestLoadTemplateIsIncomplete(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := WriteTemplate(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("err = %v, want ErrIncomplete", err)
	}
	if _, err := Load(writeFile(t, "jira_url: ftp://x\nsize_field: a\n")); errors.Is(err, ErrIncomplete) {
		t.Fatalf("bad scheme must not be ErrIncomplete: %v", err)
	}
}

func TestSetValues(t *testing.T) {
	p := writeFile(t, "# top comment\njira_url: https://old.example.com # keep\n\n# board note\ndefault_board: 3\n")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	err := SetValues(p, map[string]string{
		"jira_url":   "https://new.example.com",
		"size_field": "customfield_10050 # T-Shirt Size",
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	got := string(b)
	for _, want := range []string{"# top comment", "# board note", "default_board: 3", "jira_url: https://new.example.com", "size_field: customfield_10050 # T-Shirt Size"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "old.example.com") {
		t.Errorf("old value kept:\n%s", got)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if _, err := Load(p); err != nil {
		t.Errorf("result does not load: %v", err)
	}
}

func TestLoadDefaultsClaudeModelSonnet(t *testing.T) {
	for in, want := range map[string]string{
		"jira_url: https://a.atlassian.net\ndefault_board: 1\nsize_field: x\n":                     "sonnet",
		"jira_url: https://a.atlassian.net\ndefault_board: 1\nsize_field: x\nclaude_model: \"\"\n": "sonnet",
		"jira_url: https://a.atlassian.net\ndefault_board: 1\nsize_field: x\nclaude_model: opus\n": "opus",
	} {
		c, err := Load(writeFile(t, in))
		if err != nil {
			t.Fatal(err)
		}
		if c.ClaudeModel != want {
			t.Errorf("ClaudeModel = %q, want %q", c.ClaudeModel, want)
		}
	}
}
