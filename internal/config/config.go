// Package config handles reading and writing .worktree.yml configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bkildow/wtx/internal/disk"
)

const (
	ConfigFileName     = ".worktree.yml"
	DefaultGitDir      = ".bare"
	DefaultWorktreeDir = "worktrees"
	DefaultSharedDir   = "shared"
	DefaultMainBranch  = "main"
)

// schemaURLFormat is the GitHub raw URL of schema/worktree.schema.json at a
// git ref. Generated configs reference it, so keep the path stable.
const schemaURLFormat = "https://raw.githubusercontent.com/bkildow/wtx/%s/schema/worktree.schema.json"

// releaseVersion matches a release build version: goreleaser's 0.12.0 or a
// Makefile build on a tag, v0.12.0.
var releaseVersion = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

var (
	ErrConfigNotFound = errors.New("config file not found")
	ErrInvalidConfig  = errors.New("invalid config")
)

type Config struct {
	Version          int      `yaml:"version"`
	GitDir           string   `yaml:"git_dir"`
	WorktreeDir      string   `yaml:"worktree_dir"`
	SharedDir        string   `yaml:"shared_dir"`
	MainBranch       string   `yaml:"main_branch,omitempty"`
	Setup            []string `yaml:"setup,omitempty"`
	ParallelSetup    []string `yaml:"parallel_setup,omitempty"`
	Teardown         []string `yaml:"teardown,omitempty"`
	ParallelTeardown []string `yaml:"parallel_teardown,omitempty"`
	BackgroundSetup  bool     `yaml:"background_setup,omitempty"`
	Editor           string   `yaml:"editor,omitempty"`

	// Scripts maps a name to an executable path (relative to the project
	// root, absolute, or ~/...) run via `wtx run <name>`.
	Scripts map[string]string `yaml:"scripts,omitempty"`

	// DiskWarn gates the low-disk-space warning. It is a pointer because the
	// warning defaults to on, so the zero value cannot mean "disabled".
	DiskWarn        *bool `yaml:"disk_warn,omitempty"`
	DiskWarnPercent int   `yaml:"disk_warn_percent,omitempty"`
	DiskWarnGB      int   `yaml:"disk_warn_gb,omitempty"`

	// worktreeDirSet and sharedDirSet record whether .worktree.yml spells
	// out worktree_dir and shared_dir. Load fills omitted keys with
	// DefaultWorktreeDir and DefaultSharedDir; for checkout-layout projects
	// the project package then resolves them per clone to ~/.wtx/<name>/
	// (see project.Resolve). Read them with WorktreeDirSet and SharedDirSet;
	// SetWorktreeDir and SetSharedDir are the only writers.
	worktreeDirSet bool
	sharedDirSet   bool
}

// WorktreeDirSet reports whether .worktree.yml spells out worktree_dir.
func (c *Config) WorktreeDirSet() bool { return c.worktreeDirSet }

// SharedDirSet reports whether .worktree.yml spells out shared_dir.
func (c *Config) SharedDirSet() bool { return c.sharedDirSet }

// SetWorktreeDir records an explicit worktree_dir, as if .worktree.yml
// spelled it out. An empty dir omits the key instead, restoring
// DefaultWorktreeDir (and the per-clone default of a checkout layout).
func (c *Config) SetWorktreeDir(dir string) {
	c.WorktreeDir, c.worktreeDirSet = dir, dir != ""
	if dir == "" {
		c.WorktreeDir = DefaultWorktreeDir
	}
}

// SetSharedDir is SetWorktreeDir for shared_dir.
func (c *Config) SetSharedDir(dir string) {
	c.SharedDir, c.sharedDirSet = dir, dir != ""
	if dir == "" {
		c.SharedDir = DefaultSharedDir
	}
}

// HomeDefaults reports whether an omitted worktree_dir or shared_dir
// resolves per clone to ~/.wtx/<name>/: true for checkout-layout projects
// (wtx init) that leave at least one of them out of .worktree.yml.
func (c *Config) HomeDefaults() bool {
	return c.IsCheckoutLayout() && (!c.worktreeDirSet || !c.sharedDirSet)
}

// DiskThreshold returns the configured low-disk thresholds, or nil when disk
// warnings are disabled. Unset fields fall back to defaults; a negative value
// disables that individual bound.
func (c *Config) DiskThreshold() *disk.Threshold {
	if c.DiskWarn != nil && !*c.DiskWarn {
		return nil
	}

	t := disk.DefaultThreshold()
	switch {
	case c.DiskWarnPercent < 0:
		t.Percent = 0
	case c.DiskWarnPercent > 0:
		t.Percent = float64(c.DiskWarnPercent)
	}
	switch {
	case c.DiskWarnGB < 0:
		t.Bytes = 0
	case c.DiskWarnGB > 0:
		t.Bytes = uint64(c.DiskWarnGB) * disk.BytesPerGB
	}

	return &t
}

// IsCheckoutLayout reports whether git_dir is a checkout's .git directory
// (wtx init), so the project root is the main worktree, as opposed to a bare
// repository (wtx clone).
func (c *Config) IsCheckoutLayout() bool {
	return filepath.Base(c.GitDir) == ".git"
}

// SetupHooks is the number of setup hooks, serial and parallel, configured.
func (c *Config) SetupHooks() int {
	return len(c.Setup) + len(c.ParallelSetup)
}

// HasSetup reports whether any setup hooks, serial or parallel, are
// configured.
func (c *Config) HasSetup() bool {
	return len(c.Setup) > 0 || len(c.ParallelSetup) > 0
}

// HasTeardown reports whether any teardown hooks, serial or parallel, are
// configured.
func (c *Config) HasTeardown() bool {
	return len(c.Teardown) > 0 || len(c.ParallelTeardown) > 0
}

// MainBranchOrDefault returns the configured main branch, falling back to DefaultMainBranch.
func (c *Config) MainBranchOrDefault() string {
	if c.MainBranch != "" {
		return c.MainBranch
	}
	return DefaultMainBranch
}

func DefaultConfig() Config {
	return Config{
		Version:     1,
		GitDir:      DefaultGitDir,
		WorktreeDir: DefaultWorktreeDir,
		SharedDir:   DefaultSharedDir,
	}
}

// LayoutOnly returns a DefaultConfig that keeps only c's layout: git_dir and
// main_branch, and worktree_dir and shared_dir when c spells them out.
// Writing it resets every other setting without moving the project's git
// data, worktrees or shared files, or changing which worktree is the Main one.
func (c *Config) LayoutOnly() *Config {
	fresh := DefaultConfig()
	fresh.GitDir = c.GitDir
	fresh.MainBranch = c.MainBranch
	if c.worktreeDirSet {
		fresh.SetWorktreeDir(c.WorktreeDir)
	}
	if c.sharedDirSet {
		fresh.SetSharedDir(c.SharedDir)
	}
	return &fresh
}

// Load reads .worktree.yml from projectRoot (see Parse).
func Load(projectRoot string) (*Config, error) {
	path := filepath.Join(projectRoot, ConfigFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrConfigNotFound
		}
		return nil, err
	}
	return Parse(data)
}

// Parse decodes .worktree.yml content on top of DefaultConfig and records
// which of worktree_dir and shared_dir it sets. A key with a null value
// counts as omitted.
func Parse(data []byte) (*Config, error) {
	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, errors.Join(ErrInvalidConfig, err)
	}
	var keys map[string]any
	if err := yaml.Unmarshal(data, &keys); err != nil {
		return nil, errors.Join(ErrInvalidConfig, err)
	}
	if cfg.worktreeDirSet = keys["worktree_dir"] != nil; !cfg.worktreeDirSet {
		cfg.WorktreeDir = DefaultWorktreeDir
	}
	if cfg.sharedDirSet = keys["shared_dir"] != nil; !cfg.sharedDirSet {
		cfg.SharedDir = DefaultSharedDir
	}
	return &cfg, nil
}

func (c *Config) Save(projectRoot string) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}

	path := filepath.Join(projectRoot, ConfigFileName)
	return os.WriteFile(path, data, 0o644)
}

func Exists(projectRoot string) bool {
	path := filepath.Join(projectRoot, ConfigFileName)
	_, err := os.Stat(path)
	return err == nil
}

// schemaURL returns the URL of the .worktree.yml JSON Schema matching the
// wtx build version: the release tag for a release build (0.12.0 or v0.12.0
// both give v0.12.0), and main for anything else (dev, git describe output).
func schemaURL(version string) string {
	ref := "main"
	if releaseVersion.MatchString(version) {
		ref = "v" + strings.TrimPrefix(version, "v")
	}
	return fmt.Sprintf(schemaURLFormat, ref)
}

// renderAnnotatedConfig builds YAML with documentation comments, starting
// with a yaml-language-server modeline pointing at schemaURL(version).
// Set values are rendered uncommented; unset optional fields appear as
// commented-out examples.
func renderAnnotatedConfig(cfg *Config, version string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# yaml-language-server: $schema=%s\n", schemaURL(version))
	b.WriteString("# wtx - worktree project configuration\n")
	b.WriteString("# https://github.com/bkildow/wtx\n\n")

	b.WriteString("# Config schema version (do not change)\n")
	fmt.Fprintf(&b, "version: %d\n", cfg.Version)

	b.WriteString("\n# Path to the git directory (.bare for wtx clone, .git for wtx init)\n")
	fmt.Fprintf(&b, "git_dir: %s\n", YAMLQuote(cfg.GitDir))

	home := cfg.HomeDefaults()
	if home {
		b.WriteString("\n# Worktrees, shared files and scripts live outside the repository, per clone,\n")
		b.WriteString("# in ~/.wtx/<name>/ (worktrees/, shared/, bin/; $WTX_HOME replaces ~/.wtx).\n")
		b.WriteString("# <name> is this clone's 'git config wtx.name', else the repository directory\n")
		b.WriteString("# name. Run 'wtx init' in each clone to set it up.\n")
	}
	b.WriteString("\n# Directory for worktrees: relative to the project root, absolute, or ~/...\n")
	b.WriteString("# (~/.wtx/... honors $WTX_HOME)\n")
	switch {
	case home && !cfg.worktreeDirSet:
		b.WriteString("# An explicit value overrides the per-clone default for every clone.\n")
		b.WriteString("# worktree_dir: ~/.wtx/<name>/worktrees\n")
	default:
		fmt.Fprintf(&b, "worktree_dir: %s\n", YAMLQuote(cfg.WorktreeDir))
	}

	b.WriteString("\n# Directory for shared files (copy/ and symlink/ subdirectories); same path\n")
	b.WriteString("# rules as worktree_dir. Scripts live in a bin/ directory next to it.\n")
	switch {
	case home && !cfg.sharedDirSet:
		b.WriteString("# shared_dir: ~/.wtx/<name>/shared\n")
	default:
		fmt.Fprintf(&b, "shared_dir: %s\n", YAMLQuote(cfg.SharedDir))
	}

	b.WriteString("\n# The primary branch of the repository (used as base for new branches, branch ref protected from deletion)\n")
	if cfg.MainBranch != "" {
		fmt.Fprintf(&b, "main_branch: %s\n", YAMLQuote(cfg.MainBranch))
	} else {
		b.WriteString("# main_branch: main\n")
	}

	b.WriteString("\n# Editor for 'wtx open' (e.g. cursor, code, zed)\n")
	b.WriteString("# Falls back to $EDITOR, then auto-detects\n")
	if cfg.Editor != "" {
		fmt.Fprintf(&b, "editor: %s\n", YAMLQuote(cfg.Editor))
	} else {
		b.WriteString("# editor: cursor\n")
	}

	b.WriteString("\n# Run setup hooks in the background (default: false)\n")
	b.WriteString("# Override per-command with --background or --foreground\n")
	if cfg.BackgroundSetup {
		b.WriteString("background_setup: true\n")
	} else {
		b.WriteString("# background_setup: false\n")
	}

	b.WriteString("\n# Warn when free disk space runs low and suggest 'wtx prune' (default: on)\n")
	b.WriteString("# Checked on 'wtx add' and 'wtx status'. Set WTX_NO_DISK_WARN=1 to silence per-command.\n")
	if cfg.DiskWarn != nil && !*cfg.DiskWarn {
		b.WriteString("disk_warn: false\n")
	} else {
		b.WriteString("# disk_warn: false\n")
	}

	b.WriteString("\n# Warn below this percentage of free space (-1 to disable this bound)\n")
	if cfg.DiskWarnPercent != 0 {
		fmt.Fprintf(&b, "disk_warn_percent: %d\n", cfg.DiskWarnPercent)
	} else {
		fmt.Fprintf(&b, "# disk_warn_percent: %d\n", disk.DefaultWarnPercent)
	}

	b.WriteString("\n# Warn below this many GB of free space (-1 to disable this bound)\n")
	if cfg.DiskWarnGB != 0 {
		fmt.Fprintf(&b, "disk_warn_gb: %d\n", cfg.DiskWarnGB)
	} else {
		fmt.Fprintf(&b, "# disk_warn_gb: %d\n", disk.DefaultWarnGB)
	}

	b.WriteString("\n# Hooks run in the worktree with WTX_PROJECT_ROOT, WTX_WORKTREE_PATH,\n")
	b.WriteString("# WTX_WORKTREE_ID, WTX_BRANCH_NAME and the other variables 'wtx run --help' lists\n")
	b.WriteString("\n# Commands to run after creating a new worktree\n")
	if len(cfg.Setup) > 0 {
		b.WriteString("setup:\n")
		for _, s := range cfg.Setup {
			fmt.Fprintf(&b, "  - %s\n", YAMLQuote(s))
		}
	} else {
		b.WriteString("# setup:\n")
		b.WriteString("#   - npm install\n")
		b.WriteString("#   - cp .env.example .env\n")
	}

	b.WriteString("\n# Commands to run in parallel after creating a new worktree\n")
	b.WriteString("# These run concurrently after serial setup hooks complete\n")
	if len(cfg.ParallelSetup) > 0 {
		b.WriteString("parallel_setup:\n")
		for _, s := range cfg.ParallelSetup {
			fmt.Fprintf(&b, "  - %s\n", YAMLQuote(s))
		}
	} else {
		b.WriteString("# parallel_setup:\n")
		b.WriteString("#   - npm install\n")
		b.WriteString("#   - bundle install\n")
	}

	b.WriteString("\n# Commands to run before removing a worktree\n")
	if len(cfg.Teardown) > 0 {
		b.WriteString("teardown:\n")
		for _, t := range cfg.Teardown {
			fmt.Fprintf(&b, "  - %s\n", YAMLQuote(t))
		}
	} else {
		b.WriteString("# teardown:\n")
		b.WriteString("#   - docker compose down\n")
	}

	b.WriteString("\n# Commands to run in parallel before removing a worktree\n")
	b.WriteString("# These run concurrently after serial teardown hooks complete\n")
	if len(cfg.ParallelTeardown) > 0 {
		b.WriteString("parallel_teardown:\n")
		for _, t := range cfg.ParallelTeardown {
			fmt.Fprintf(&b, "  - %s\n", YAMLQuote(t))
		}
	} else {
		b.WriteString("# parallel_teardown:\n")
		b.WriteString("#   - docker compose down\n")
		b.WriteString("#   - make clean\n")
	}

	b.WriteString("\n# Named scripts run via 'wtx run <name>' from any worktree\n")
	b.WriteString("# Paths are executables: relative to the project root, absolute, or ~/...\n")
	b.WriteString("# Executables in the bin/ directory next to shared_dir run by file name without\n")
	b.WriteString("# an entry here (e.g. 'wtx run refresh'); an entry here wins over bin/.\n")
	if len(cfg.Scripts) > 0 {
		b.WriteString("scripts:\n")
		names := make([]string, 0, len(cfg.Scripts))
		for name := range cfg.Scripts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(&b, "  %s: %s\n", YAMLQuote(name), YAMLQuote(cfg.Scripts[name]))
		}
	} else {
		b.WriteString("# scripts:\n")
		b.WriteString("#   refresh: bin/refresh-snapshot\n")
		b.WriteString("#   seed: bin/seed\n")
	}

	return b.String()
}

// YAMLQuote wraps a string in double quotes if it contains characters
// that need quoting in YAML or would not read back as that string (true,
// 2024, null, - x), otherwise returns it bare.
func YAMLQuote(s string) string {
	if strings.ContainsAny(s, ":{}[]&*?|>!%#`@,\"'\\$\n\t") || s == "" || strings.TrimSpace(s) != s || !readsAsString(s) {
		return fmt.Sprintf("%q", s)
	}
	return s
}

// readsAsString reports whether s, written as a bare YAML scalar, decodes
// back to the string s rather than a bool, number, null or collection.
func readsAsString(s string) bool {
	var v any
	return yaml.Unmarshal([]byte(s), &v) == nil && v == s
}

// WriteAnnotatedWithValues writes .worktree.yml using cfg's values, with
// documentation comments for every field. version is the wtx build version,
// which picks the schema the file references (see schemaURL).
func WriteAnnotatedWithValues(projectRoot string, cfg *Config, version string) error {
	content := renderAnnotatedConfig(cfg, version)
	path := filepath.Join(projectRoot, ConfigFileName)
	return os.WriteFile(path, []byte(content), 0o644)
}
