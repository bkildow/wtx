package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkildow/wtx/internal/ui"
)

// excludePatterns are the file patterns managed by wtx that should be
// added to the repository's info/exclude file.
var excludePatterns = []string{
	SetupStateFile,
	SetupLogFile,
}

const excludeHeader = "# wtx managed files"

// EnsureGitExclude ensures that wtx-managed file patterns are listed in
// the repository's info/exclude file so they don't appear as untracked.
func EnsureGitExclude(gitDir string, dryRun bool) error {
	_, err := writeExclude(gitDir, excludePatterns, "update managed exclusions in", dryRun)
	return err
}

// ExcludeSharedPath lists rel, a path relative to the worktree root, in the
// repository's info/exclude file as an anchored pattern, so git ignores a
// shared file in every worktree. The pattern has no trailing slash: it must
// match the symlink a worktree holds as well as a real directory.
func ExcludeSharedPath(gitDir, rel string, dryRun bool) error {
	pattern := "/" + EscapeIgnorePattern(filepath.ToSlash(rel))
	excludePath := ExcludePath(gitDir)
	wrote, err := writeExclude(gitDir, []string{pattern}, "add "+pattern+" to", dryRun)
	if err != nil {
		return fmt.Errorf("%s is shared, but adding %s to %s failed: %w\n  add that line yourself so git ignores it", rel, pattern, excludePath, err)
	}
	if wrote {
		ui.Info(fmt.Sprintf("  added %s to %s so git ignores it", pattern, excludePath))
	}
	return nil
}

// ExcludePath is the info/exclude file of the repository at gitDir.
func ExcludePath(gitDir string) string {
	return filepath.Join(gitDir, "info", "exclude")
}

// writeExclude adds the missing patterns to gitDir's info/exclude and
// reports whether it wrote the file. Under dry-run it prints notice
// followed by the file's path instead.
func writeExclude(gitDir string, patterns []string, notice string, dryRun bool) (bool, error) {
	excludePath := ExcludePath(gitDir)
	existing, err := os.ReadFile(excludePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	updated := managedExclude(existing, patterns)
	if string(updated) == string(existing) {
		return false, nil
	}
	if dryRun {
		ui.DryRunNotice(notice + " " + excludePath)
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(excludePath, updated, 0o600)
}

// ManagedExclude returns the updated exclusions, preserving custom content.
func ManagedExclude(existing []byte) []byte {
	return managedExclude(existing, excludePatterns)
}

// managedExclude appends the patterns existing lacks, under the wtx header,
// preserving all existing patterns and comments.
func managedExclude(existing []byte, patterns []string) []byte {
	present := make(map[string]bool)
	for _, line := range strings.Split(string(existing), "\n") {
		present[strings.TrimSpace(line)] = true
	}

	var missing []string
	for _, p := range patterns {
		if !present[strings.TrimSpace(p)] {
			missing = append(missing, p)
		}
	}

	if len(missing) == 0 {
		return existing
	}

	var buf strings.Builder
	buf.Write(existing)

	// Ensure we start on a new line if the file has content without a trailing newline.
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		buf.WriteByte('\n')
	}

	if !present[excludeHeader] {
		buf.WriteString(excludeHeader + "\n")
	}
	for _, p := range missing {
		buf.WriteString(p)
		buf.WriteByte('\n')
	}

	return []byte(buf.String())
}

// EscapeIgnorePattern escapes p so a gitignore pattern matches it
// literally: glob characters and backslashes, and trailing spaces, which
// git would otherwise strip.
func EscapeIgnorePattern(p string) string {
	var buf strings.Builder
	trimmed := strings.TrimRight(p, " ")
	for _, r := range trimmed {
		if strings.ContainsRune(`*?[\`, r) {
			buf.WriteByte('\\')
		}
		buf.WriteRune(r)
	}
	buf.WriteString(strings.Repeat(`\ `, len(p)-len(trimmed)))
	return buf.String()
}
