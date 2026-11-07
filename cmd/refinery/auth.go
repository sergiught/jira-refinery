package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/sergiught/jira-refinery/internal/config"
	"github.com/sergiught/jira-refinery/internal/credentials"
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
			path, _ := cmd.Flags().GetString("config")
			if path == "" {
				p, err := config.DefaultPath()
				if err != nil {
					return err
				}
				path = p
			}
			_, err := runSetup(cmd.Context(), path, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			return err
		},
	}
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
