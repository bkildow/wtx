// Package cmd implements the CLI commands for the wtx worktree manager.
package cmd

import (
	"fmt"
	"os"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/bkildow/wtx/internal/ui"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

var dryRun bool

var rootCmd = &cobra.Command{
	Use:           "wtx",
	Short:         "A smarter git worktree workflow",
	Long:          "A smarter git worktree workflow.\n\nAI agents: run 'wtx skill' for usage instructions (skip if a wtx skill is already loaded).",
	Version:       version,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// A --json run writes only its document, so it skips theme setup.
		if structured, _ := cmd.Flags().GetBool("json"); structured {
			return nil
		}
		if theme := os.Getenv("WTX_THEME"); theme != "" {
			ui.ApplyTheme(theme)
		}
		return nil
	},
}

func init() {
	rootCmd.Version = fmt.Sprintf("%s (commit %s, built %s)", version, commit, date)

	// Detect color capabilities against stderr so colors work even when
	// stdout is piped (e.g. wtx cd under the shell wrapper function).
	// Override the default Writer (targets stdout) so lipgloss.Println /
	// lipgloss.Sprint detect against stderr.
	lipgloss.Writer = colorprofile.NewWriter(os.Stderr, os.Environ())

	rootCmd.PersistentFlags().BoolVar(&dryRun, "dry-run", false, "Show what would be done without making changes")
	rootCmd.PersistentFlags().BoolVar(&ui.Verbose, "verbose", false, "Show git commands being executed")
	rootCmd.AddCommand(newSkillCmd())
	rootCmd.AddCommand(newCloneCmd())
	rootCmd.AddCommand(newInitCmd())
	rootCmd.AddCommand(newAddCmd())
	rootCmd.AddCommand(newListCmd())
	rootCmd.AddCommand(newRemoveCmd())
	rootCmd.AddCommand(newSetupCmd())
	rootCmd.AddCommand(newBootstrapCmd())
	rootCmd.AddCommand(newRunCmd())
	rootCmd.AddCommand(newCdCmd())
	rootCmd.AddCommand(newApplyCmd())
	rootCmd.AddCommand(newShareCmd())
	rootCmd.AddCommand(newConfigCmd())
	rootCmd.AddCommand(newCompletionCmd())
	rootCmd.AddCommand(newShellInitCmd())
	rootCmd.AddCommand(newOpenCmd())
	rootCmd.AddCommand(newStatusCmd())
	rootCmd.AddCommand(newLogsCmd())
	rootCmd.AddCommand(newWaitCmd())
	rootCmd.AddCommand(newSyncCmd())
	rootCmd.AddCommand(newPruneCmd())
	rootCmd.AddCommand(newRepairCmd())
	rootCmd.AddCommand(newDoctorCmd())
	rootCmd.AddCommand(newRootCmd())
	rootCmd.AddCommand(newRunSetupCmd())
	rootCmd.AddCommand(newClaudeCmd())
	rootCmd.AddCommand(newHerdrCmd())
}

func Execute() error {
	return rootCmd.Execute()
}

func IsDryRun() bool {
	return dryRun
}
