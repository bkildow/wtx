package cmd

import (
	"context"
	"strings"
	"time"

	"github.com/bkildow/wtx/internal/claude"
	"github.com/bkildow/wtx/internal/git"
	"github.com/bkildow/wtx/internal/project"
	"github.com/spf13/cobra"
)

// hookSessionStartTimeout bounds the SessionStart hook, which delays every
// new Claude Code session until it exits.
const hookSessionStartTimeout = 10 * time.Second

const sessionStartHooks = "This wtx worktree's setup hooks (the `setup` and `parallel_setup` commands in .worktree.yml: services, databases, installed dependencies, build output)"

const sessionStartRunning = sessionStartHooks + " may still be running in the background, so don't wait on them up front. " +
	"Before anything that depends on what they set up, run `wtx wait . --timeout 90s`: exit 0 means ready, 75 means still running (run it again), and 2 means setup failed, so read `wtx logs .` and tell the user what broke."

func newClaudeSessionStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "session-start",
		Short: "SessionStart hook: tell Claude when this worktree's setup is still running or failed",
		Long: `A Claude Code SessionStart hook. It reads the hook payload on stdin and checks
the setup of the worktree containing its cwd, like 'wtx wait . --timeout 0'.
While setup is still running or after it failed, it prints a note for Claude's
context; otherwise, and outside a wtx worktree, it prints nothing. It always
exits 0, so it never blocks a session.

Install it for every project with 'wtx claude init --global'.`,
		Args: cobra.NoArgs,
		RunE: runClaudeSessionStart,
	}
}

// runClaudeSessionStart never fails: any error means there is nothing to say.
func runClaudeSessionStart(cmd *cobra.Command, _ []string) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), hookSessionStartTimeout)
	defer cancel()

	payload, err := readHookPayload(cmd.InOrStdin())
	if err != nil || payload.Cwd == "" {
		return nil
	}
	note := sessionStartNote(ctx, payload.Cwd)
	if note == "" {
		return nil
	}
	_ = writeJSON(cmd.OutOrStdout(), map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":     claude.HookSessionStart,
		"additionalContext": note,
	}})
	return nil
}

// sessionStartNote is what Claude should know about setup in the managed
// worktree containing cwd, or "" when it is ready or cwd is in none.
func sessionStartNote(ctx context.Context, cwd string) string {
	clone, err := project.Open(ctx, cwd, project.Options{BatchMode: true})
	if err != nil {
		return ""
	}
	managed, err := clone.ManagedWorktrees(ctx)
	if err != nil {
		return ""
	}
	wt, ok := worktreeContaining(managed, cwd)
	if !ok {
		return ""
	}

	// Check once without waiting, like wtx wait --timeout 0.
	snap := project.ReadSetupSnapshot(setupTargets(clone.Config(), []git.WorktreeInfo{wt})[0])
	switch {
	case snap.State != nil && snap.State.Status == project.SetupFailed:
		return sessionStartFailed(newSetupJSON(snap.Path, snap.State))
	case !snap.Settled():
		return sessionStartRunning
	default:
		return ""
	}
}

func sessionStartFailed(setup *setupJSON) string {
	note := sessionStartHooks + " failed"
	if firstLine, _, _ := strings.Cut(setup.Error, "\n"); firstLine != "" {
		note += ": " + firstLine
	}
	note += ", so what they set up may be missing. "
	if setup.LogFile != "" {
		return note + "Read `wtx logs .` and tell the user what broke before relying on it."
	}
	return note + "No setup log was kept; tell the user, who can re-run it with `wtx setup . --foreground`."
}
