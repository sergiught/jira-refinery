package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/sergiught/jira-refinery/internal/config"
	"github.com/sergiught/jira-refinery/internal/credentials"
	"github.com/sergiught/jira-refinery/internal/jira"
)

// maxCandidates caps the size-field list shown during setup.
const maxCandidates = 15

// runSetup guides the user through config and credentials, verifies them
// against JIRA, writes the config (URL and size field only) and finally saves
// the credentials in the keyring. Prompts go to prompt, success lines to out.
func runSetup(ctx context.Context, path string, in io.Reader, out, prompt io.Writer) (*config.Config, error) {
	r := bufio.NewReader(in)

	var (
		url       string
		sizeField string
		urlChange bool

		defaultBoard int
	)
	cfg, err := config.Load(path)
	switch {
	case err == nil:
		url, sizeField, defaultBoard = cfg.JiraURL, cfg.SizeField, cfg.DefaultBoard
		_, _ = fmt.Fprintf(prompt, "Logging in to %s\n", cfg.Site())
	case errors.Is(err, config.ErrNotFound):
		if err := config.WriteTemplate(path); err != nil {
			return nil, fmt.Errorf("cannot create config: %w", err)
		}
		sizeField = "Story Points"
		urlChange = true
	case errors.Is(err, config.ErrIncomplete):
		var cur string
		cur, sizeField, defaultBoard = currentValues(path)
		if url, err = config.ParseSiteURL(cur); err != nil {
			urlChange = true
		}
	default:
		return nil, err
	}

	if urlChange {
		for {
			_, _ = fmt.Fprint(prompt, "JIRA site URL (e.g. your-company.atlassian.net): ")
			line, err := readLine(r)
			if err != nil {
				return nil, err
			}
			if url, err = config.ParseSiteURL(line); err != nil {
				_, _ = fmt.Fprintln(prompt, err)
				continue
			}
			break
		}
	}
	site := (&config.Config{JiraURL: url}).Site()

	_, _ = fmt.Fprintln(prompt, "Create an API token at https://id.atlassian.com/manage-profile/security/api-tokens")
	_, _ = fmt.Fprint(prompt, "JIRA email: ")
	email, err := readLine(r)
	if err != nil {
		return nil, err
	}
	_, _ = fmt.Fprint(prompt, "JIRA API token: ")
	var token string
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		b, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(prompt)
		if err != nil {
			return nil, fmt.Errorf("read token: %w", err)
		}
		token = string(b)
	} else if token, err = readLine(r); err != nil {
		return nil, err
	}
	email, token = strings.TrimSpace(email), strings.TrimSpace(token)
	if email == "" || token == "" {
		return nil, errors.New("email and token must not be empty")
	}

	jc := jira.New(url, email, token, nil)
	if err := jc.Myself(ctx); err != nil {
		if errors.Is(err, jira.ErrUnauthorized) {
			return nil, fmt.Errorf("JIRA rejected these credentials for %s; nothing was saved", site)
		}
		return nil, fmt.Errorf("cannot reach JIRA at %s: %w; nothing was saved", url, err)
	}

	values := map[string]string{}
	if urlChange {
		values["jira_url"] = url
	}
	if _, err := jc.ResolveSizeField(ctx, sizeField); err != nil {
		sf, err := pickSizeField(ctx, jc, r, prompt)
		if err != nil {
			return nil, err
		}
		values["size_field"] = sf.ID + " # " + sf.Name
	}
	if defaultBoard == 0 {
		id, err := pickDefaultBoard(ctx, jc, r, prompt)
		if err != nil {
			return nil, err
		}
		if id > 0 {
			values["default_board"] = strconv.Itoa(id)
		}
	}
	if len(values) > 0 {
		if err := config.SetValues(path, values); err != nil {
			return nil, fmt.Errorf("cannot update config: %w", err)
		}
	}
	cfg, err = config.Load(path)
	if err != nil {
		return nil, err
	}

	if err := credentials.Save(site, credentials.Creds{Email: email, Token: token}); err != nil {
		return nil, err
	}
	_, _ = fmt.Fprintf(out, "Saved JIRA credentials for %s in the system keyring.\n", site)
	for _, name := range []string{"JIRA_EMAIL", "JIRA_API_TOKEN"} {
		if os.Getenv(name) != "" {
			_, _ = fmt.Fprintf(prompt, "note: %s is set in your environment and overrides the saved value\n", name)
		}
	}
	return cfg, nil
}

// currentValues reads jira_url, size_field and default_board from an incomplete config file.
func currentValues(path string) (jiraURL, sizeField string, defaultBoard int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", 0
	}
	var c struct {
		JiraURL      string `yaml:"jira_url"`
		SizeField    string `yaml:"size_field"`
		DefaultBoard int    `yaml:"default_board"`
	}
	if yaml.Unmarshal(data, &c) != nil {
		return "", "", 0
	}
	return strings.TrimSpace(c.JiraURL), strings.TrimSpace(c.SizeField), c.DefaultBoard
}

// pickSizeField lists candidate fields and asks until one is chosen.
func pickSizeField(ctx context.Context, jc *jira.Client, r *bufio.Reader, prompt io.Writer) (jira.SizeField, error) {
	cands, err := jc.SizeFieldCandidates(ctx)
	if err != nil {
		return jira.SizeField{}, err
	}
	if len(cands) > maxCandidates {
		cands = cands[:maxCandidates]
	}
	_, _ = fmt.Fprintln(prompt, "Could not find the configured size field. Candidate fields:")
	for i, c := range cands {
		_, _ = fmt.Fprintf(prompt, "  %d) %s (%s)\n", i+1, c.Name, c.ID)
	}
	for {
		_, _ = fmt.Fprint(prompt, "Size field (number, or a field name/ID): ")
		line, err := readLine(r)
		if err != nil {
			return jira.SizeField{}, err
		}
		line = strings.TrimSpace(line)
		if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(cands) {
			return cands[n-1], nil
		}
		sf, err := jc.ResolveSizeField(ctx, line)
		if err != nil {
			_, _ = fmt.Fprintln(prompt, err)
			continue
		}
		return sf, nil
	}
}

// pickDefaultBoard lists the user's boards and asks which one is the default.
// It returns 0 when the user skips (blank or end of input) or boards cannot be
// listed; only a read failure is an error.
func pickDefaultBoard(ctx context.Context, jc *jira.Client, r *bufio.Reader, prompt io.Writer) (int, error) {
	boards, err := jc.Boards(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(prompt, "could not list boards: %v; pick one in the UI\n", err)
		return 0, nil
	}
	sort.Slice(boards, func(i, j int) bool { return boards[i].Name < boards[j].Name })
	shown := boards
	if len(shown) > maxCandidates {
		shown = shown[:maxCandidates]
	}
	_, _ = fmt.Fprintln(prompt, "Default board candidates:")
	for i, b := range shown {
		_, _ = fmt.Fprintf(prompt, "  %d) %s (%d)\n", i+1, b.Name, b.ID)
	}
	if len(boards) > len(shown) {
		_, _ = fmt.Fprintf(prompt, "  … and %d more; type #<board ID>\n", len(boards)-len(shown))
	}
	for {
		_, _ = fmt.Fprint(prompt, "Default board (number from the list, #<board ID>, or blank to choose in the UI): ")
		line, err := readLine(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, nil
			}
			return 0, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return 0, nil
		}
		if id, ok := strings.CutPrefix(line, "#"); ok {
			if n, err := strconv.Atoi(id); err == nil {
				for _, b := range boards {
					if b.ID == n {
						_, _ = fmt.Fprintf(prompt, "Default board: %s (%d)\n", b.Name, b.ID)
						return n, nil
					}
				}
			}
		} else if n, err := strconv.Atoi(line); err == nil {
			if n >= 1 && n <= len(shown) {
				b := shown[n-1]
				_, _ = fmt.Fprintf(prompt, "Default board: %s (%d)\n", b.Name, b.ID)
				return b.ID, nil
			}
			for _, b := range boards {
				if b.ID == n {
					_, _ = fmt.Fprintf(prompt, "Default board: %s (%d)\n", b.Name, b.ID)
					return n, nil
				}
			}
		}
		_, _ = fmt.Fprintf(prompt, "not a board: %s\n", line)
	}
}

// readLine reads one line, tolerating a final line without a newline.
func readLine(r *bufio.Reader) (string, error) {
	s, err := r.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || s == "") {
		return "", fmt.Errorf("read input: %w", err)
	}
	return s, nil
}
