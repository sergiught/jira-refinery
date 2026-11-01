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
jira_email: me@acme.com
jira_token: filetok
default_board: 42
size_field: customfield_10016
claude_bin: /usr/bin/claude
claude_model: sonnet
`

func TestLoadValid(t *testing.T) {
	t.Setenv("JIRA_API_TOKEN", "")
	t.Setenv("JIRA_EMAIL", "")
	c, err := Load(writeFile(t, fullYAML))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		JiraURL:      "https://acme.atlassian.net",
		JiraEmail:    "me@acme.com",
		JiraToken:    "filetok",
		DefaultBoard: 42,
		SizeField:    "customfield_10016",
		ClaudeBin:    "/usr/bin/claude",
		ClaudeModel:  "sonnet",
	}
	if *c != want {
		t.Fatalf("got %+v, want %+v", *c, want)
	}
}

func TestLoadEnvTokenOverrides(t *testing.T) {
	t.Setenv("JIRA_API_TOKEN", "envtok")
	c, err := Load(writeFile(t, fullYAML))
	if err != nil {
		t.Fatal(err)
	}
	if c.JiraToken != "envtok" {
		t.Fatalf("token = %q", c.JiraToken)
	}
}

func TestLoadEnvEmailOverrides(t *testing.T) {
	t.Setenv("JIRA_API_TOKEN", "")
	t.Setenv("JIRA_EMAIL", "canary@example.test")
	c, err := Load(writeFile(t, fullYAML))
	if err != nil {
		t.Fatal(err)
	}
	if c.JiraEmail != "canary@example.test" {
		t.Fatalf("email = %q", c.JiraEmail)
	}
}

func TestLoadEnvEmailSatisfiesValidation(t *testing.T) {
	t.Setenv("JIRA_API_TOKEN", "")
	t.Setenv("JIRA_EMAIL", "canary@example.test")
	y := "jira_url: https://a.net\njira_email: \"\"\njira_token: t\nsize_field: Story Points\n"
	c, err := Load(writeFile(t, y))
	if err != nil {
		t.Fatal(err)
	}
	if c.JiraEmail != "canary@example.test" {
		t.Fatalf("email = %q", c.JiraEmail)
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv("JIRA_API_TOKEN", "")
	t.Setenv("JIRA_EMAIL", "")
	y := "jira_url: https://a.net\njira_email: e\njira_token: t\nsize_field: Story Points\n"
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
	for _, f := range []string{"jira_url", "jira_email", "jira_token", "size_field"} {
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
	if p != "/x/cfg/tl-jira-view/config.yaml" {
		t.Fatalf("path = %q", p)
	}
}
