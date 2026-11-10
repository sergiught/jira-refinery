package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/charmbracelet/log"
	"github.com/spf13/cobra"

	"github.com/sergiught/jira-refinery/internal/build"
	"github.com/sergiught/jira-refinery/internal/config"
)

// configCreatedError is returned when no config existed and a template was written.
type configCreatedError struct{ path string }

func (e *configCreatedError) Error() string {
	return fmt.Sprintf("created %s: run \"refinery auth login\" to set up", e.path)
}

func (e *configCreatedError) Is(target error) bool { return target == errConfigCreated }

var errConfigCreated = errors.New("config created")

// loadConfig loads the config at path (the default path when empty). When the
// file is missing it writes the template and returns errConfigCreated.
func loadConfig(path string) (*config.Config, error) {
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return nil, err
		}
		path = p
	}
	cfg, err := config.Load(path)
	if errors.Is(err, config.ErrNotFound) {
		if err := config.WriteTemplate(path); err != nil {
			return nil, fmt.Errorf("cannot create config: %w", err)
		}
		return nil, &configCreatedError{path: path}
	}
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func newRootCmd() *cobra.Command {
	var (
		configPath string
		port       int
		noOpen     bool
	)
	cmd := &cobra.Command{
		Use:           "refinery",
		Short:         "A local web UI over JIRA Cloud",
		Version:       build.String(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return serve(cmd.Context(), configPath, port, noOpen)
		},
	}
	cmd.PersistentFlags().StringVar(&configPath, "config", "", "path to config file")
	cmd.Flags().IntVar(&port, "port", 0, "port to listen on (0 = random)")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "do not open the browser")
	cmd.AddCommand(newAuthCmd())
	cmd.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "refinery %s\n", build.String())
		},
	})
	return cmd
}

func execute() int {
	log.SetDefault(log.NewWithOptions(os.Stderr, log.Options{ReportTimestamp: true, TimeFormat: "15:04:05"}))
	if err := newRootCmd().ExecuteContext(context.Background()); err != nil {
		log.Error(err)
		return 1
	}
	return 0
}
