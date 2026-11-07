package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/sergiught/jira-refinery/internal/config"
	"github.com/sergiught/jira-refinery/internal/credentials"
	"github.com/sergiught/jira-refinery/internal/jira"
)

func newAuthCmd() *cobra.Command {
	auth := &cobra.Command{
		Use:   "auth",
		Short: "Manage JIRA credentials in the system keyring",
		Args:  cobra.NoArgs,
	}
	auth.AddCommand(newLoginCmd(), newLogoutCmd(), newStatusCmd())
	return auth
}

// authConfig loads the config named by the persistent --config flag.
func authConfig(cmd *cobra.Command) (*config.Config, error) {
	path, _ := cmd.Flags().GetString("config")
	return loadConfig(path)
}

func newLoginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Verify JIRA credentials and save them in the system keyring",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := authConfig(cmd)
			if err != nil {
				return err
			}
			site := cfg.Site()
			stderr := cmd.ErrOrStderr()
			in := cmd.InOrStdin()
			r := bufio.NewReader(in)

			_, _ = fmt.Fprint(stderr, "JIRA email: ")
			email, err := readLine(r)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprint(stderr, "JIRA API token: ")
			var token string
			if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				b, err := term.ReadPassword(int(f.Fd()))
				_, _ = fmt.Fprintln(stderr)
				if err != nil {
					return fmt.Errorf("read token: %w", err)
				}
				token = string(b)
			} else if token, err = readLine(r); err != nil {
				return err
			}
			email, token = strings.TrimSpace(email), strings.TrimSpace(token)
			if email == "" || token == "" {
				return errors.New("email and token must not be empty")
			}

			if err := jira.New(cfg.JiraURL, email, token, nil).Myself(cmd.Context()); err != nil {
				if errors.Is(err, jira.ErrUnauthorized) {
					return fmt.Errorf("JIRA rejected these credentials for %s; nothing was saved", site)
				}
				return fmt.Errorf("cannot reach JIRA at %s: %w; nothing was saved", cfg.JiraURL, err)
			}
			if err := credentials.Save(site, credentials.Creds{Email: email, Token: token}); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Saved JIRA credentials for %s in the system keyring.\n", site)
			for _, name := range []string{"JIRA_EMAIL", "JIRA_API_TOKEN"} {
				if os.Getenv(name) != "" {
					_, _ = fmt.Fprintf(stderr, "note: %s is set in your environment and overrides the saved value\n", name)
				}
			}
			return nil
		},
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

func newLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove saved JIRA credentials from the system keyring",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := authConfig(cmd)
			if err != nil {
				return err
			}
			site := cfg.Site()
			existed, err := credentials.Delete(site)
			if err != nil {
				return err
			}
			if existed {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Removed JIRA credentials for %s.\n", site)
			} else {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "No saved JIRA credentials for %s.\n", site)
			}
			return nil
		},
	}
}

func newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show where JIRA credentials come from, without printing them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := authConfig(cmd)
			if err != nil {
				return err
			}
			site := cfg.Site()
			_, src, rerr := credentials.Resolve(site)
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "site:  %s\nemail: %s\ntoken: %s\n", site, src.Email, src.Token)
			if errors.Is(rerr, credentials.ErrUnavailable) {
				_, _ = fmt.Fprintln(out, "note:  no system keyring available; only JIRA_EMAIL and JIRA_API_TOKEN are used")
			} else if rerr != nil && !errors.Is(rerr, credentials.ErrMissing) {
				_, _ = fmt.Fprintf(out, "note:  %v\n", rerr)
			}
			return nil
		},
	}
}
