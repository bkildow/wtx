// Package claude manages Claude Code hook configuration for wtx projects.
package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SettingsFile is where the worktree hooks live, relative to the directory
// ConfigureHooks writes into.
const SettingsFile = ".claude/settings.local.json"

// GlobalSettingsFile is the user's Claude Code settings, relative to the home
// directory ConfigureSessionStartHook writes into.
const GlobalSettingsFile = ".claude/settings.json"

// Hook event names used by Claude Code.
const (
	HookWorktreeCreate = "WorktreeCreate"
	HookWorktreeRemove = "WorktreeRemove"
	HookSessionStart   = "SessionStart"
)

// hookSpec is how wtx handles one Claude Code hook event.
type hookSpec struct {
	subcommand string // after "<binary> claude "
	matcher    string
}

var hookSpecs = map[string]hookSpec{
	HookWorktreeCreate: {subcommand: "hook-worktree-create"},
	HookWorktreeRemove: {subcommand: "hook-worktree-remove"},
	HookSessionStart:   {subcommand: "session-start", matcher: "startup"},
}

// The hooks a project's settings get, and those the user's settings get.
var (
	worktreeEvents     = []string{HookWorktreeCreate, HookWorktreeRemove}
	sessionStartEvents = []string{HookSessionStart}
)

// HookCommand is the command a hook for event runs.
func HookCommand(binary, event string) string {
	return binary + " claude " + hookSpecs[event].subcommand
}

// ConfigureHooks writes WorktreeCreate and WorktreeRemove hooks into
// .claude/settings.local.json, deep-merging with any existing settings.
// binary is the command to invoke (e.g. "wtx" or "/opt/bin/wtx").
func ConfigureHooks(projectRoot, binary string) error {
	return configureEvents(filepath.Join(projectRoot, SettingsFile), binary, worktreeEvents)
}

// ConfigureSessionStartHook writes the SessionStart hook into the user's
// ~/.claude/settings.json under home, deep-merging with existing settings.
func ConfigureSessionStartHook(home, binary string) error {
	return configureEvents(filepath.Join(home, GlobalSettingsFile), binary, sessionStartEvents)
}

// configureEvents points the managed hook for each event in the settings file
// at path to binary, adding a hook group for an event that has none.
func configureEvents(path, binary string, events []string) error {
	existing, err := readSettings(path)
	if err != nil {
		return err
	}

	hooks, ok := existing["hooks"].(map[string]any)
	if !ok {
		if existing["hooks"] != nil {
			return fmt.Errorf("hooks must be an object")
		}
		hooks = make(map[string]any)
	}
	for _, event := range events {
		groups, ok := hooks[event].([]any)
		if !ok && hooks[event] != nil {
			return fmt.Errorf("%s hooks must be an array", event)
		}
		found := false
		for _, value := range groups {
			group, _ := value.(map[string]any)
			entries, _ := group["hooks"].([]any)
			for _, entry := range entries {
				hook, _ := entry.(map[string]any)
				if isManagedHook(hook, event, binary) {
					hook["command"] = HookCommand(binary, event)
					found = true
				}
			}
		}
		if !found {
			groups = append(groups, hookGroups(binary, event)...)
		}
		hooks[event] = groups
	}
	existing["hooks"] = hooks

	return writeSettings(path, existing)
}

// hookGroups is the hook configuration wtx generates for event.
func hookGroups(binary, event string) []any {
	return []any{map[string]any{
		"matcher": hookSpecs[event].matcher,
		"hooks": []any{
			map[string]any{"type": "command", "command": HookCommand(binary, event)},
		},
	}}
}

// IsHooksConfigured checks whether both managed wtx worktree hooks are present.
func IsHooksConfigured(projectRoot string) bool {
	return hasManagedHooks(filepath.Join(projectRoot, SettingsFile), worktreeEvents)
}

// IsSessionStartConfigured checks whether the user's ~/.claude/settings.json
// under home has the managed SessionStart hook.
func IsSessionStartConfigured(home string) bool {
	return hasManagedHooks(filepath.Join(home, GlobalSettingsFile), sessionStartEvents)
}

// hasManagedHooks reports whether the settings file at path has a managed
// hook for every event.
func hasManagedHooks(path string, events []string) bool {
	settings, err := readSettings(path)
	if err != nil {
		return false
	}
	hooksMap, ok := settings["hooks"].(map[string]any)
	if !ok {
		return false
	}

	for _, event := range events {
		found := false
		groups, _ := hooksMap[event].([]any)
		for _, value := range groups {
			group, _ := value.(map[string]any)
			entries, _ := group["hooks"].([]any)
			for _, entry := range entries {
				hook, _ := entry.(map[string]any)
				if isManagedHook(hook, event, "") {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// RemoveHooks removes recognized wtx worktree hooks from
// .claude/settings.local.json, preserving custom hooks and other settings.
func RemoveHooks(projectRoot string) error {
	path := filepath.Join(projectRoot, SettingsFile)

	settings, err := readSettings(path)
	if err != nil {
		return err
	}

	hooks, ok := settings["hooks"]
	if !ok {
		return nil
	}

	hooksMap, ok := hooks.(map[string]any)
	if !ok {
		return nil
	}

	for _, event := range worktreeEvents {
		groups, ok := hooksMap[event].([]any)
		if !ok {
			continue
		}
		keptGroups := make([]any, 0, len(groups))
		for _, value := range groups {
			group, _ := value.(map[string]any)
			entries, ok := group["hooks"].([]any)
			if !ok {
				keptGroups = append(keptGroups, value)
				continue
			}
			kept := make([]any, 0, len(entries))
			removed := false
			for _, entry := range entries {
				hook, _ := entry.(map[string]any)
				if isManagedHook(hook, event, "") {
					removed = true
				} else {
					kept = append(kept, entry)
				}
			}
			if !removed {
				keptGroups = append(keptGroups, value)
			} else if len(kept) > 0 {
				group["hooks"] = kept
				keptGroups = append(keptGroups, group)
			}
		}
		if len(keptGroups) == 0 {
			delete(hooksMap, event)
		} else {
			hooksMap[event] = keptGroups
		}
	}

	if len(hooksMap) == 0 {
		delete(settings, "hooks")
	} else {
		settings["hooks"] = hooksMap
	}

	return writeSettings(path, settings)
}

// isManagedHook reports whether hook runs a wtx hook command this package
// generates: requestedBinary, or a plain path to a wtx executable. Shell
// expressions that happen to contain a managed command are not recognized.
func isManagedHook(hook map[string]any, event, requestedBinary string) bool {
	if hook["type"] != "command" {
		return false
	}
	command, ok := hook["command"].(string)
	if !ok {
		return false
	}
	binary, ok := strings.CutSuffix(command, " claude "+hookSpecs[event].subcommand)
	if !ok {
		return false
	}
	if requestedBinary != "" && binary == requestedBinary {
		return true
	}
	if strings.ContainsAny(binary, " \t\r\n;|&$`<>\\\"'") {
		return false
	}
	return filepath.Base(binary) == "wtx"
}

func readSettings(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]any), nil
		}
		return nil, err
	}

	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, err
	}

	if settings == nil {
		settings = make(map[string]any)
	}
	return settings, nil
}

func writeSettings(path string, settings map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	// Keep shell commands such as "a && b 2>/dev/null" readable instead of
	// escaping & and > to \u0026 and \u003e.
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(settings); err != nil {
		return err
	}
	return replaceFile(path, buf.Bytes())
}

// replaceFile swaps data in for the file at path in one rename, so Claude Code
// never reads a half-written settings file and a failed write keeps the old
// one. A symlinked file (as dotfiles managers make) is replaced at its
// target, so the link survives, and an existing file keeps its mode.
func replaceFile(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails harmlessly once renamed
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
