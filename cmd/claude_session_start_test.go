package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkildow/wtx/internal/claude"
	"github.com/bkildow/wtx/internal/project"
)

func TestClaudeSessionStart(t *testing.T) {
	tests := []struct {
		name    string
		state   *project.SetupState
		log     string
		cwd     func(root, worktree string) string
		stdin   string // overrides the payload built from cwd
		noHooks bool   // the project has no setup hooks
		old     bool   // the worktree is past project.SetupStartGrace
		want    []string
	}{
		{
			name:  "complete",
			state: &project.SetupState{Status: project.SetupComplete},
			want:  []string{"have finished", "ready"},
		},
		{
			name:  "skipped",
			state: &project.SetupState{Status: project.SetupSkipped},
			want:  []string{"were skipped", "wtx setup . --foreground"},
		},
		{
			name: "setup not started yet",
			want: []string{"may still be running", "wtx wait . --timeout 90s"},
		},
		{name: "no setup recorded", old: true, want: []string{"no record of running", "wtx setup . --foreground"}},
		{name: "project without setup hooks", state: &project.SetupState{Status: project.SetupComplete}, noHooks: true},
		{
			// PID is this test process, so the running state stays running.
			name:  "still running",
			state: &project.SetupState{Status: project.SetupRunning, PID: os.Getpid(), HooksTotal: 2},
			want:  []string{"may still be running", "wtx wait . --timeout 90s", "wtx logs ."},
		},
		{
			name:  "still running, from a subdirectory",
			state: &project.SetupState{Status: project.SetupRunning, PID: os.Getpid(), HooksTotal: 2},
			cwd: func(_, worktree string) string {
				sub := filepath.Join(worktree, "sub")
				_ = os.Mkdir(sub, 0o755)
				return sub
			},
			want: []string{"wtx wait . --timeout 90s"},
		},
		{
			name:  "failed with a log",
			state: &project.SetupState{Status: project.SetupFailed, Error: "1 setup hook(s) failed\nmore"},
			log:   "npm ERR!\n",
			want:  []string{"failed: 1 setup hook(s) failed,", "wtx logs ."},
		},
		{
			name:  "failed without a log",
			state: &project.SetupState{Status: project.SetupFailed, Error: "boom"},
			want:  []string{"failed: boom,", "wtx setup . --foreground"},
		},
		{
			name:  "project root",
			state: &project.SetupState{Status: project.SetupFailed, Error: "boom"},
			cwd:   func(root, _ string) string { return root },
		},
		{
			name: "outside a project",
			cwd:  func(string, string) string { return os.TempDir() },
		},
		{name: "empty stdin", stdin: " "},
		{name: "invalid JSON", stdin: "{broken"},
		{name: "no cwd", stdin: `{"hook_event_name":"SessionStart"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			worktree := newSetupProject(t)
			root, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			if !tt.noHooks {
				f, err := os.OpenFile(filepath.Join(root, ".worktree.yml"), os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.WriteString("setup: [\"true\"]\n")
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if tt.old {
				past := time.Now().Add(-2 * project.SetupStartGrace)
				if err := os.Chtimes(filepath.Join(worktree, ".git"), past, past); err != nil {
					t.Fatal(err)
				}
			}
			state := tt.state
			if tt.log != "" {
				withLog := *tt.state
				withLog.LogFile = project.SetupLogPath(worktree)
				state = &withLog
			}
			writeSetupFixture(t, worktree, state, tt.log)
			info := captureUI(t)

			stdin := tt.stdin
			if stdin == "" {
				cwd := worktree
				if tt.cwd != nil {
					cwd = tt.cwd(root, worktree)
				}
				data, _ := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "source": "startup", "cwd": cwd})
				stdin = string(data)
			}

			var out bytes.Buffer
			command := newClaudeSessionStartCmd()
			command.SetContext(context.Background())
			command.SetIn(strings.NewReader(stdin))
			command.SetOut(&out)
			if err := runClaudeSessionStart(command, nil); err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if info.Len() != 0 {
				t.Errorf("wrote to stderr: %q", info.String())
			}

			if len(tt.want) == 0 {
				if out.Len() != 0 {
					t.Fatalf("stdout = %q, want nothing", out.String())
				}
				return
			}
			var got struct {
				HookSpecificOutput struct {
					HookEventName     string `json:"hookEventName"`
					AdditionalContext string `json:"additionalContext"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
			}
			if got.HookSpecificOutput.HookEventName != claude.HookSessionStart {
				t.Errorf("hookEventName = %q", got.HookSpecificOutput.HookEventName)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.HookSpecificOutput.AdditionalContext, want) {
					t.Errorf("additionalContext = %q, want it to contain %q", got.HookSpecificOutput.AdditionalContext, want)
				}
			}
		})
	}
}

func TestClaudeInitGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir()) // --global needs no project
	captureUI(t)

	command := newClaudeInitCmd()
	command.SetContext(context.Background())
	if err := command.ParseFlags([]string{"--global", "--binary", "/opt/bin/wtx"}); err != nil {
		t.Fatal(err)
	}
	if err := runClaudeInit(command, nil); err != nil {
		t.Fatal(err)
	}
	if !claude.IsSessionStartConfigured(home) {
		t.Fatal("SessionStart hook not written to ~/.claude/settings.json")
	}
	data, err := os.ReadFile(filepath.Join(home, claude.GlobalSettingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"/opt/bin/wtx claude session-start"`) || strings.Contains(string(data), "Worktree") {
		t.Errorf("settings = %s, want only the SessionStart hook with the given binary", data)
	}
}
