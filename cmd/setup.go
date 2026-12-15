package cmd

import (
	"fmt"

	"github.com/bkildow/wtx/internal/git"
	"github.com/bkildow/wtx/internal/project"
	"github.com/bkildow/wtx/internal/ui"
	"github.com/spf13/cobra"
)

func newSetupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "setup [name]",
		Short:             "Run setup hooks from .worktree.yml on an existing worktree",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeWorktreeNames,
		RunE:              runSetup,
	}
	cmd.Flags().Bool("background", false, "Run setup hooks in the background")
	cmd.Flags().Bool("foreground", false, "Run setup hooks in the foreground (blocking)")
	cmd.MarkFlagsMutuallyExclusive("background", "foreground")
	return cmd
}

func runSetup(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	dry := IsDryRun()

	clone, err := openClone(ctx)
	if err != nil {
		return err
	}
	cfg := clone.Config()

	if !cfg.HasSetup() {
		ui.Info("No setup hooks configured in .worktree.yml")
		return nil
	}

	wts, err := clone.Worktrees(ctx)
	if err != nil {
		return err
	}
	if len(wts.Managed) == 0 {
		return fmt.Errorf("no worktrees found")
	}

	selected, err := selectWorktree(args, wts.Managed)
	if err != nil {
		if ui.IsUserAbort(err) {
			return nil
		}
		return err
	}

	if err := checkSetupNotRunning(selected); err != nil {
		return err
	}

	if err := project.EnsureGitExclude(clone.GitDir(), dry); err != nil {
		return err
	}
	return startSetup(cmd, clone, wts, selected, dry, "Running setup for: "+selected.Branch)
}

// startSetup runs the setup hooks on wt, in the background or foreground as
// --background, --foreground and background_setup decide. wts is the Clone's
// worktree listing, reused for the hooks' environment.
func startSetup(cmd *cobra.Command, clone *project.Clone, wts project.Worktrees, wt git.WorktreeInfo, dry bool, msg string) error {
	root, cfg := clone.Root(), clone.Config()
	background, err := resolveBackgroundMode(cmd, cfg)
	if err != nil {
		return err
	}
	if !dry {
		if _, err := project.ReconcileSetupState(wt.Path); err != nil {
			return err
		}
	}
	if background {
		return runSetupBackground(root, wt.Path, wt.Branch, cfg, dry, msg)
	}
	env := clone.ProjectEnv(project.NewTemplateVars(root, wt.Path, wt.Branch), wts)
	return runSetupForeground(cmd, cfg, env, dry, msg)
}

// checkSetupNotRunning refuses a worktree whose setup is still running. It
// resolves the state read-only, so a dry run never rewrites a dead process's
// state.
func checkSetupNotRunning(wt git.WorktreeInfo) error {
	state, err := project.ResolveSetupStatus(wt.Path)
	if err != nil {
		return err
	}
	if state != nil && state.Status == project.SetupRunning {
		return fmt.Errorf("setup already running for %s (PID %d) — check 'wtx status' or 'wtx logs %s'",
			wt.Branch, state.PID, wt.Branch)
	}
	return nil
}
