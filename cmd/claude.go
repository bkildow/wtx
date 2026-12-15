package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bkildow/wtx/internal/claude"
	"github.com/bkildow/wtx/internal/project"
	"github.com/bkildow/wtx/internal/ui"
	"github.com/spf13/cobra"
)

// Timeouts for hook operations. Hooks run inside Claude Code's sandbox,
// so they must complete promptly or risk blocking the agent session.
const (
	hookCreateTimeout  = 60 * time.Second
	hookRemoveTimeout  = 30 * time.Second
	hookPayloadTimeout = 5 * time.Second
)

// hookPayload is the JSON structure Claude Code sends on stdin for hook events.
// See https://code.claude.com/docs/en/hooks for the payload schema.
type hookPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	Name           string `json:"name"`          // WorktreeCreate: worktree slug
	WorktreePath   string `json:"worktree_path"` // WorktreeRemove: absolute path
}

func newClaudeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "claude",
		Short: "Claude Code integration",
		Long:  "Commands for integrating wtx with Claude Code hooks.",
	}

	cmd.AddCommand(newClaudeInitCmd())
	cmd.AddCommand(newClaudeHookWorktreeCreateCmd())
	cmd.AddCommand(newClaudeHookWorktreeRemoveCmd())
	cmd.AddCommand(newClaudeSessionStartCmd())

	return cmd
}

func newClaudeInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Configure Claude Code hooks for this project",
		Long: `Writes WorktreeCreate and WorktreeRemove hooks to .claude/settings.local.json so that Claude Code agents create worktrees through wtx.

With --global, writes only the SessionStart hook ('wtx claude session-start') to
~/.claude/settings.json instead, for every project: a session that starts in a
worktree of a project with setup hooks is told how its setup went.`,
		Args: cobra.NoArgs,
		RunE: runClaudeInit,
	}
	cmd.Flags().String("binary", "wtx", "Path or name of the wtx binary to use in hook commands")
	cmd.Flags().Bool("global", false, "Install the SessionStart hook in ~/.claude/settings.json for every project")
	return cmd
}

func newClaudeHookWorktreeCreateCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "hook-worktree-create",
		Short:  "Handle Claude Code WorktreeCreate hook",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   runClaudeHookWorktreeCreate,
	}
}

func newClaudeHookWorktreeRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "hook-worktree-remove",
		Short:  "Handle Claude Code WorktreeRemove hook",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   runClaudeHookWorktreeRemove,
	}
}

func runClaudeInit(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	binary, _ := cmd.Flags().GetString("binary")
	if global, _ := cmd.Flags().GetBool("global"); global {
		return runClaudeInitGlobal(binary)
	}

	clone, err := openClone(ctx)
	if err != nil {
		return err
	}
	projectRoot, cfg := clone.Root(), clone.Config()

	// The hooks go into shared/symlink; never create it under a ~/.wtx/<name>
	// this clone has not set up.
	if err := clone.CheckOwned(); err != nil {
		return err
	}

	// Write hooks to shared/symlink so all worktrees get a symlink via wtx apply.
	sharedTarget := filepath.Join(clone.SharedDir(), "symlink")

	if claude.IsHooksConfigured(sharedTarget) {
		ui.Info("Claude Code hooks are already configured, updating...")
	}

	settingsPath := filepath.Join(sharedTarget, claude.SettingsFile)
	dryRun := IsDryRun()
	if dryRun {
		ui.DryRunNotice("write " + settingsPath)
	} else {
		if err := claude.ConfigureHooks(sharedTarget, binary); err != nil {
			return fmt.Errorf("failed to configure hooks: %w", err)
		}
		ui.Success("Configured Claude Code hooks in shared/symlink/.claude/settings.local.json")
	}
	ui.Info("  WorktreeCreate -> " + claude.HookCommand(binary, claude.HookWorktreeCreate))
	ui.Info("  WorktreeRemove -> " + claude.HookCommand(binary, claude.HookWorktreeRemove))

	// Apply to all existing worktrees so they get the symlink immediately.
	filtered, err := clone.ManagedWorktrees(ctx)
	if err != nil {
		ui.Warning("Could not list worktrees: " + err.Error())
		return nil
	}
	// A dry run writes no settings, so Apply cannot preview the link to a
	// settings file (or the .claude directory holding it) that shared/symlink
	// does not hold yet.
	previewLink := false
	if dryRun {
		_, err := os.Lstat(settingsPath)
		previewLink = os.IsNotExist(err)
	}
	for _, wt := range filtered {
		if wt.Prunable {
			// Applying would recreate the deleted directory.
			ui.Warning(fmt.Sprintf("Skipping worktree %s: its directory is missing", cmp.Or(wt.Branch, wt.Path)))
			continue
		}
		vars := project.NewTemplateVars(projectRoot, wt.Path, wt.Branch)
		if _, err := project.Apply(projectRoot, wt.Path, cfg, dryRun, &vars, nil, project.KeepExisting); err != nil {
			ui.Warning(fmt.Sprintf("Could not apply to worktree %s: %s", wt.Branch, err.Error()))
			continue
		}
		if previewLink {
			// A target that exists already got its link previewed by Apply.
			link, target := project.PlannedSymlink(sharedTarget, wt.Path, claude.SettingsFile)
			if _, err := os.Lstat(target); os.IsNotExist(err) {
				ui.DryRunNotice(fmt.Sprintf("symlink %s -> %s", link, target))
			}
		}
	}
	if dryRun {
		ui.DryRunNotice(fmt.Sprintf("apply hooks to %d existing worktrees", len(filtered)))
		return nil
	}
	ui.Success(fmt.Sprintf("Applied hooks to %d existing worktrees", len(filtered)))
	if home, err := os.UserHomeDir(); err == nil && !claude.IsSessionStartConfigured(home) {
		suggest := "wtx claude init --global"
		if binary != "wtx" {
			suggest += " --binary " + ui.ShellQuote(binary)
		}
		ui.Info("Run '" + suggest + "' to tell Claude how a worktree's setup went when a session starts.")
	}

	return nil
}

// runClaudeInitGlobal writes the SessionStart hook to ~/.claude/settings.json.
// It needs no Project, so it runs from any directory.
func runClaudeInitGlobal(binary string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	settingsPath := filepath.Join(home, claude.GlobalSettingsFile)
	if claude.IsSessionStartConfigured(home) {
		ui.Info("The Claude Code SessionStart hook is already configured, updating...")
	}
	if IsDryRun() {
		ui.DryRunNotice("write " + settingsPath)
	} else {
		if err := claude.ConfigureSessionStartHook(home, binary); err != nil {
			return fmt.Errorf("failed to configure hooks in %s: %w", settingsPath, err)
		}
		ui.Success("Configured the Claude Code SessionStart hook in " + settingsPath)
	}
	ui.Info("  SessionStart (startup) -> " + claude.HookCommand(binary, claude.HookSessionStart))
	return nil
}

func runClaudeHookWorktreeCreate(cmd *cobra.Command, _ []string) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), hookCreateTimeout)
	defer cancel()

	hctx, err := loadHookContext(ctx)
	if err != nil {
		return err
	}

	clone := hctx.clone
	projectRoot, cfg := clone.Root(), clone.Config()
	if err := clone.CheckOwned(); err != nil {
		return err
	}
	runner := clone.Runner()

	// Ensure git excludes are configured (non-fatal if sandbox blocks it).
	if err := project.EnsureGitExclude(clone.GitDir(), false); err != nil {
		ui.Warning("Could not configure git excludes: " + err.Error())
	}

	// Skip git fetch — Claude Code hooks run in a sandbox that restricts
	// writes to .bare/, and fetch requires network access. The branch
	// checks read local refs only, which is sufficient.

	branch := hctx.payload.Name
	worktreePath := filepath.Join(clone.WorktreesDir(), branch)

	// If the worktree already exists and is valid, just return its path.
	gitMarker := filepath.Join(worktreePath, ".git")
	if _, err := os.Stat(gitMarker); err == nil {
		fmt.Println(worktreePath)
		return nil
	}
	// Directory exists but is not a valid worktree — clean up leftover from failed create.
	if _, err := os.Stat(worktreePath); err == nil {
		ui.Warning("Directory exists but is not a valid worktree, recreating: " + worktreePath)
		if err := os.RemoveAll(worktreePath); err != nil {
			return fmt.Errorf("failed to clean up invalid worktree directory: %w", err)
		}
	}

	hasRemote, err := runner.HasRemoteBranch(ctx, branch)
	if err != nil {
		return fmt.Errorf("branch check failed: %w", err)
	}
	exists := hasRemote || runner.HasLocalBranch(ctx, branch)
	startPoint, err := newBranchStartPoint(ctx, runner, cfg, branch, "", exists)
	if err != nil {
		return err
	}

	ui.Step("Adding worktree for branch: " + branch)
	if exists {
		if err := runner.WorktreeAdd(ctx, worktreePath, branch); err != nil {
			return fmt.Errorf("worktree add failed: %w", err)
		}
	} else {
		if err := runner.WorktreeAddNew(ctx, worktreePath, branch, startPoint); err != nil {
			return fmt.Errorf("worktree add (new branch) failed: %w", err)
		}
	}

	vars := project.NewTemplateVars(projectRoot, worktreePath, branch)
	include := resolveIncludeSource(ctx, clone)
	result, err := project.Apply(projectRoot, worktreePath, cfg, false, &vars, include, project.ReplaceExisting)
	if err != nil {
		return fmt.Errorf("apply shared files failed: %w", err)
	}

	msg := fmt.Sprintf("Worktree created: %s (%d included, %d copied, %d symlinked)",
		ui.DisplayPath(projectRoot, worktreePath), result.Included, result.Copied, result.Symlinked)

	// Launch setup hooks in background if configured.
	// runSetupBackground prints the worktree path to stdout on its own.
	hasHooks := cfg.HasSetup()
	if hasHooks {
		if err := runSetupBackground(projectRoot, worktreePath, branch, cfg, false, msg); err != nil {
			// Setup hook failure is non-fatal — the worktree is still usable.
			ui.Warning("Background setup failed to start: " + err.Error())
			fmt.Println(worktreePath)
		}
		return nil
	}

	// No hooks — print path directly.
	ui.Success(msg)
	fmt.Println(worktreePath)
	return nil
}

func runClaudeHookWorktreeRemove(cmd *cobra.Command, _ []string) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), hookRemoveTimeout)
	defer cancel()

	hctx, err := loadHookContext(ctx)
	if err != nil {
		return err
	}

	clone := hctx.clone
	cfg := clone.Config()
	worktreePath := hctx.payload.WorktreePath
	runner := clone.Runner()

	// Ask git which branch the worktree has; fall back to the path below the
	// worktrees dir. A listing error only loses the git lookup.
	worktrees, _ := runner.WorktreeList(ctx)
	branch, err := branchFromWorktreePath(worktrees, clone.WorktreesDir(), worktreePath)
	if err != nil {
		return fmt.Errorf("cannot determine branch from worktree path: %w", err)
	}

	// Terminate any in-progress background setup.
	terminateBackgroundSetup(worktreePath, branch, false)

	// Run teardown hooks.
	all := project.ClassifyWorktrees(worktrees, clone.Root(), clone.Layout(), cfg.MainBranchOrDefault())
	env := clone.ProjectEnv(project.NewTemplateVars(clone.Root(), worktreePath, branch), all)
	runTeardownHooks(ctx, cfg, env, false)

	// Force remove — Claude agents may have uncommitted changes.
	ui.Step("Removing worktree: " + branch)
	if err := runner.WorktreeRemove(ctx, worktreePath, true); err != nil {
		return fmt.Errorf("worktree remove failed: %w", err)
	}

	branchKept := deleteBranchOrKeep(ctx, runner, branch)

	ui.Success(removedWorktreeMessage(branch, branchKept))
	return nil
}

// hookContext bundles common state resolved during hook initialization.
type hookContext struct {
	payload hookPayload
	clone   *project.Clone
}

// loadHookContext reads the JSON payload from stdin, validates it, resolves the
// project root, and opens its Clone. Both hook handlers share this setup.
// Hooks ignore --dry-run, and BatchMode keeps their git commands from
// prompting and their teardown hooks off Claude Code's stdin pipe.
func loadHookContext(ctx context.Context) (*hookContext, error) {
	payload, err := readHookPayload(os.Stdin)
	if err != nil {
		return nil, err
	}

	// Validate required fields based on event type.
	switch payload.HookEventName {
	case claude.HookWorktreeCreate:
		if payload.Name == "" {
			return nil, fmt.Errorf("name is required in WorktreeCreate payload")
		}
	case claude.HookWorktreeRemove:
		if payload.WorktreePath == "" {
			return nil, fmt.Errorf("worktree_path is required in WorktreeRemove payload")
		}
	}

	projectRoot, err := resolveProjectRoot(payload)
	if err != nil {
		return nil, err
	}
	clone, err := project.OpenAt(ctx, projectRoot, project.Options{BatchMode: true})
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return &hookContext{payload: payload, clone: clone}, nil
}

// readHookPayload parses the JSON hook payload from the given reader.
// Claude Code's pipe may never send EOF, so a timeout prevents indefinite blocking.
func readHookPayload(r io.Reader) (hookPayload, error) {
	type result struct {
		payload hookPayload
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		var p hookPayload
		err := json.NewDecoder(r).Decode(&p)
		ch <- result{p, err}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			if errors.Is(res.err, io.EOF) {
				return hookPayload{}, fmt.Errorf("no payload received on stdin")
			}
			return hookPayload{}, fmt.Errorf("invalid JSON payload: %w", res.err)
		}
		return res.payload, nil
	case <-time.After(hookPayloadTimeout):
		return hookPayload{}, fmt.Errorf("timed out waiting for hook payload on stdin (no data received within 5s)")
	}
}

// resolveProjectRoot determines the project root from the hook payload.
func resolveProjectRoot(payload hookPayload) (string, error) {
	if payload.Cwd != "" {
		root, err := project.FindRoot(payload.Cwd) // raw-load: the root comes from the hook payload's cwd; the caller opens it with OpenAt
		if err == nil {
			return root, nil
		}
	}

	return "", fmt.Errorf("could not find wtx project root from payload (cwd=%q)", payload.Cwd)
}
