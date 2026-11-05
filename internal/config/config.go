// Package config loads and validates ~/.config/refinery/config.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/sergiught/jira-refinery/internal/appdir"
)

// ErrNotFound is returned by Load when the config file does not exist.
var ErrNotFound = errors.New("config not found")

type Config struct {
	JiraURL      string `yaml:"jira_url"`
	JiraEmail    string `yaml:"jira_email"`
	JiraToken    string `yaml:"jira_token"`
	DefaultBoard int    `yaml:"default_board"`
	SizeField    string `yaml:"size_field"`
	ClaudeBin    string `yaml:"claude_bin"`
	ClaudeModel  string `yaml:"claude_model"`
}

// DefaultPath returns $XDG_CONFIG_HOME (or ~/.config) + /refinery/config.yaml.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	dir, err := appdir.Dir(base)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// Load reads path, applies the JIRA_API_TOKEN and JIRA_EMAIL overrides and defaults, and validates.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if tok := os.Getenv("JIRA_API_TOKEN"); tok != "" {
		c.JiraToken = tok
	}
	if email := os.Getenv("JIRA_EMAIL"); email != "" {
		c.JiraEmail = email
	}
	c.JiraURL = strings.TrimRight(strings.TrimSpace(c.JiraURL), "/")
	if c.ClaudeBin == "" {
		c.ClaudeBin = "claude"
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate reports every missing required field in a single error.
func (c *Config) Validate() error {
	var missing []string
	for _, f := range []struct{ name, val string }{
		{"jira_url", c.JiraURL},
		{"jira_email", c.JiraEmail},
		{"jira_token", c.JiraToken},
		{"size_field", c.SizeField},
	} {
		if strings.TrimSpace(f.val) == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("config missing required fields: %s", strings.Join(missing, ", "))
	}
	return nil
}

const template = `# refinery configuration

# Base URL of your JIRA Cloud site (no trailing slash needed).
jira_url: https://your-company.atlassian.net

# Email of the Atlassian account that owns the API token.
# The JIRA_EMAIL environment variable overrides this value.
jira_email: you@your-company.com

# JIRA API token. The JIRA_API_TOKEN environment variable overrides this value.
jira_token: ""

# Optional: board id to open by default (0 or omitted = none).
default_board: 0

# Story-size field: its display name (e.g. "Story Points") or "customfield_NNNNN".
size_field: Story Points

# Optional: path to the claude binary (default "claude").
claude_bin: claude

# Optional: model passed to claude (empty = claude's default).
claude_model: ""
`

// WriteTemplate creates path (and parent dirs) with a commented template, mode 0600.
// It never overwrites an existing file.
func WriteTemplate(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(template); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
