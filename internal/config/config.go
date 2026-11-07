// Package config loads and validates ~/.config/refinery/config.yaml.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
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

// Load reads path, applies defaults, rejects legacy credential keys, and validates.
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
	var legacy map[string]any
	if err := yaml.Unmarshal(data, &legacy); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	_, hasEmail := legacy["jira_email"]
	_, hasToken := legacy["jira_token"]
	if hasEmail || hasToken {
		return nil, fmt.Errorf("%s: jira_email and jira_token are no longer read from the config file; run \"refinery auth login\" and delete those lines", path)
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
		{"size_field", c.SizeField},
	} {
		if strings.TrimSpace(f.val) == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("config missing required fields: %s", strings.Join(missing, ", "))
	}
	u, err := url.Parse(c.JiraURL)
	const schemeMsg = "jira_url must start with https:// (http:// is allowed only for localhost)"
	if err != nil || u.Hostname() == "" {
		return errors.New(schemeMsg)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	local := host == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return errors.New(schemeMsg)
	}
	if u.User != nil {
		return errors.New("jira_url must not contain a username or password")
	}
	if strings.EqualFold(host, placeholderHost) {
		return errors.New("jira_url is still the template placeholder; set it to your JIRA site")
	}
	return nil
}

// Site returns the lowercased host (port kept) of jira_url.
func (c *Config) Site() string {
	u, err := url.Parse(c.JiraURL)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch u.Scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}
	return host
}

// placeholderHost is the host in the written template; Validate rejects it.
const placeholderHost = "your-company.atlassian.net"

const template = `# refinery configuration

# Base URL of your JIRA Cloud site (no trailing slash needed).
jira_url: https://` + placeholderHost + `

# Credentials are never stored in this file. Run "refinery auth login" to save
# them in your system keyring, or set JIRA_EMAIL and JIRA_API_TOKEN.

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
		_ = f.Close()
		return err
	}
	return f.Close()
}
