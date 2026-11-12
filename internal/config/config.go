// Package config loads and validates ~/.config/refinery/config.yaml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/sergiught/jira-refinery/internal/appdir"
)

// ErrNotFound is returned by Load when the config file does not exist.
var ErrNotFound = errors.New("config not found")

// ErrIncomplete matches the Load errors that guided setup can fix: a missing
// jira_url or size_field, or the template placeholder URL.
var ErrIncomplete = errors.New("config incomplete")

type incompleteError struct{ msg string }

func (e *incompleteError) Error() string        { return e.msg }
func (e *incompleteError) Is(target error) bool { return target == ErrIncomplete }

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
	if c.ClaudeModel == "" {
		c.ClaudeModel = "sonnet"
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
		return &incompleteError{"config missing required fields: " + strings.Join(missing, ", ")}
	}
	return checkSiteURL(c.JiraURL)
}

// checkSiteURL applies the jira_url rules shared by Validate and ParseSiteURL.
func checkSiteURL(raw string) error {
	u, err := url.Parse(raw)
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
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return errors.New("jira_url must be just the site, such as https://your-company.atlassian.net")
	}
	if strings.EqualFold(host, placeholderHost) {
		return &incompleteError{"jira_url is still the template placeholder; set it to your JIRA site"}
	}
	return nil
}

// ParseSiteURL turns user input such as "acme.atlassian.net" into a validated
// jira_url value.
func ParseSiteURL(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", errors.New("JIRA site URL must not be empty")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	s = strings.TrimRight(s, "/")
	if err := checkSiteURL(s); err != nil {
		return "", err
	}
	return s, nil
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

# Optional: model passed to claude (empty = sonnet).
claude_model: sonnet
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

// SetValues sets top-level scalar keys in the YAML file at path, keeping
// comments and other keys. Missing keys are appended. A value may carry a line
// comment after a " # " separator, e.g. "customfield_10050 # T-Shirt Size".
// The file is replaced atomically with mode 0600.
func SetValues(path string, values map[string]string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s: top level is not a mapping", path)
	}
	m := doc.Content[0]
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val, comment, _ := strings.Cut(values[k], " # ")
		var node *yaml.Node
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == k {
				node = m.Content[i+1]
				break
			}
		}
		if node == nil {
			node = &yaml.Node{Kind: yaml.ScalarNode}
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, node)
		}
		tag := "!!str"
		if k == "default_board" {
			tag = "!!int"
		}
		*node = yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: val, LineComment: comment}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
