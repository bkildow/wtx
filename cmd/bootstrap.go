package cmd

import (
	"cmp"
	"context"
	"fmt"

	"github.com/bkildow/wtx/internal/project"
	"github.com/bkildow/wtx/internal/ui"
	"github.com/spf13/cobra"
)

func newBootstrapCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bootstrap [name]",
		Short: "Finish a worktree another tool created, then run setup hooks",
		Long: `Finishes a worktree that another tool created with a plain 'git worktree add'
the way 'wtx add' finishes its own: makes it usable on a bare repository, adds
git excludes, applies .worktreeinclude and shared files, and runs setup hooks.
Meant for a fresh checkout; use 'wtx apply' to refresh an existing one.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeWorktreeNames,
		RunE:              runBootstrap,
	}
	cmd.Flags().Bool("background", false, "Run setup hooks in the background")
	cmd.Flags().Bool("foreground", false, "Run setup hooks in the foreground (blocking)")
	cmd.Flags().Bool("skip-setup", false, "Finish the worktree without running setup hooks")
	cmd.MarkFlagsMutuallyExclusive("background", "foreground")
	return cmd
}

func runBootstrap(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	dry := IsDryRun()

	clone, err := openClone(ctx)
	if err != nil {
		return err
	}
	cfg := clone.Config()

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
	display := ui.DisplayPath(clone.Root(), selected.Path)
	if selected.Prunable {
		return fmt.Errorf("%s: its directory %s is missing", cmp.Or(selected.Branch, display), display)
	}

	if err := checkSetupNotRunning(selected); err != nil {
		return err
	}

	result, err := prepareCheckout(ctx, clone, includeSource(ctx, clone, wts), selected.Path, selected.Branch, dry)
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("Bootstrapped worktree: %s (%d included, %d copied, %d symlinked)",
		display, result.Included, result.Copied, result.Symlinked)

	skipSetup, _ := cmd.Flags().GetBool("skip-setup")
	switch {
	case !cfg.HasSetup():
	case skipSetup:
		markSetupSkipped(selected.Path, dry)
	default:
		return startSetup(cmd, clone, wts, selected, dry, msg)
	}
	ui.Success(msg)
	fmt.Println(selected.Path)
	return nil
}

// prepareCheckout finishes a checkout that a plain 'git worktree add' created
// outside wtx (herdr, T3 Code, by hand) the way 'wtx add' does, short of
// running setup hooks: it makes the checkout usable on a bare repository,
// adds wtx's git excludes, and applies .worktreeinclude and shared files.
// include is the .worktreeinclude source (nil for none).
func prepareCheckout(ctx context.Context, clone *project.Clone, include *project.IncludeSource, path, branch string, dry bool) (project.ApplyResult, error) {
	if err := clone.Runner().FinishWorktree(ctx, path, branch); err != nil {
		return project.ApplyResult{}, err
	}
	if err := project.EnsureGitExclude(clone.GitDir(), dry); err != nil {
		ui.Warning("Could not configure git excludes: " + err.Error())
	}
	vars := project.NewTemplateVars(clone.Root(), path, branch)
	return project.Apply(clone.Root(), path, clone.Config(), dry, &vars, include, project.ReplaceExisting)
}
