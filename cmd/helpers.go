package cmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/terminal"
	"github.com/mgreau/zen/internal/ui"
	"github.com/mgreau/zen/internal/worktree"
	"github.com/spf13/cobra"
)

// homeDir returns the user's home directory.
func homeDir() string {
	return os.Getenv("HOME")
}

// agentFlag is the optional --agent override shared by commands that launch an
// agent (review, work, resume). Empty means "use the configured default".
var agentFlag string

// addAgentFlag registers the shared --agent flag on a command.
func addAgentFlag(cmd *cobra.Command) {
	cmd.Flags().StringVar(&agentFlag, "agent", "", "Agent to use: claude or codex (defaults to config)")
}

// resolveAgent builds the agent for the current invocation, honouring --agent.
// An unrecognised --agent value is an error rather than a silent fallback.
func resolveAgent() (agent.Agent, error) {
	if kind := agent.Kind(cfg.AgentKind(agentFlag)); !kind.Valid() {
		return nil, fmt.Errorf("invalid agent %q: must be \"claude\" or \"codex\"", kind)
	}
	return cfg.NewAgent(agentFlag), nil
}

// stackFlag is the optional --stack override shared by commands that launch an
// agent. It beats every stack key in config.
var stackFlag string

// addStackFlag registers the shared --stack flag on a command.
func addStackFlag(cmd *cobra.Command) {
	cmd.Flags().StringVar(&stackFlag, "stack", "", "Agent stack to launch the session through: a path or a name on PATH (overrides config)")
}

// resolveStack picks and validates the agent stack for a session in repo, or
// returns nil when none is configured. Call it before creating a terminal tab
// so a bad value fails the command first.
func resolveStack(mode config.StackMode, repo string) (*config.StackRef, error) {
	return cfg.ResolveStack(mode, repo, stackFlag)
}

// stackModeFor maps a worktree kind to the stack keys that apply to it.
func stackModeFor(t worktree.Type) config.StackMode {
	if t == worktree.TypePRReview {
		return config.ReviewStack
	}
	return config.WorkStack
}

// printStack reports the stack a session launches through, if any.
func printStack(ref *config.StackRef) {
	if ref != nil {
		fmt.Printf("Stack: %s\n", ui.CyanText(ref.Value))
	}
}

// prepareLaunch readies the agent to launch in workDir (starting Codex's
// remote-control daemon when needed), reporting progress and any fallback.
func prepareLaunch(ag agent.Agent, workDir string) agent.Agent {
	if ag.NeedsLaunchPrep() {
		ui.LogInfo(fmt.Sprintf("Preparing %s remote control...", ag.Kind()))
	}
	prepared, err := ag.PrepareLaunch(workDir)
	if err != nil {
		ui.LogWarn(fmt.Sprintf("%s remote control unavailable, launching without it: %v", ag.Kind(), err))
	}
	return prepared
}

// hasAgentSession reports whether the agent has any session for the worktree.
func hasAgentSession(ag agent.Agent, worktreePath string) bool {
	sessions, _ := ag.FindSessions(worktreePath)
	return len(sessions) > 0
}

// ensurePrompts installs each embedded slash-command prompt that works with
// ag (see promptSupported) and is not in its prompts directory yet, so a zen
// upgrade brings new prompts without running zen setup again. Prompts already
// there are left alone.
func ensurePrompts(ag agent.Agent) {
	ensurePromptsFrom(EmbeddedCommands, ag)
}

// ensurePromptsFrom is ensurePrompts reading the prompts from fsys's
// commands directory, and returns the names it installed.
func ensurePromptsFrom(fsys fs.FS, ag agent.Agent) []string {
	entries, err := fs.ReadDir(fsys, "commands")
	if err != nil {
		return nil // no embedded prompts (shouldn't happen in a proper build)
	}
	var installed []string
	for _, e := range entries {
		if e.IsDir() || !promptSupported(e.Name(), ag) {
			continue
		}
		data, err := fs.ReadFile(fsys, "commands/"+e.Name())
		if err != nil {
			continue
		}
		name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		wrote, err := ag.EnsurePrompt(name, data)
		if err != nil {
			ui.LogInfo(fmt.Sprintf("Warning: could not install /%s prompt: %v", name, err))
			continue
		}
		if wrote {
			ui.LogInfo(fmt.Sprintf("Installed /%s prompt for %s", name, ag.Kind()))
			installed = append(installed, name)
		}
	}
	return installed
}

// ensureImportPrompt installs /zen-import for Claude Code when it is
// missing. /zen-import is typed in a Claude session zen didn't start, so it
// can't be installed on first use like /review-pr; zen installs it from
// commands you run anyway. It installs only that prompt, and only for someone
// who already has zen's /review-pr in ~/.claude/commands (from zen setup or a
// review), so a user who declined the prompts at setup, or who only uses
// Codex, gets nothing.
func ensureImportPrompt() {
	ensureImportPromptFrom(EmbeddedCommands)
}

func ensureImportPromptFrom(fsys fs.FS) []string {
	ag := cfg.NewAgent(string(agent.Claude))
	if _, err := os.Stat(filepath.Join(ag.PromptsDir(), "review-pr.md")); err != nil {
		return nil
	}
	data, err := fs.ReadFile(fsys, "commands/zen-import.md")
	if err != nil {
		return nil
	}
	wrote, err := ag.EnsurePrompt("zen-import", data)
	if err != nil {
		ui.LogInfo(fmt.Sprintf("Warning: could not install /zen-import prompt: %v", err))
		return nil
	}
	if !wrote {
		return nil
	}
	ui.LogInfo("Installed /zen-import prompt for claude")
	return []string{"zen-import"}
}

// humanSize formats a byte count for display.
func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// forgetTerminalSession removes the configured terminal's record of the session
// zen opened in a worktree that has just been deleted, so agent-deck does not
// keep listing a dead session. Best effort: a failure is a warning, since the
// worktree is already gone.
func forgetTerminalSession(worktreePath string) {
	removed, err := terminal.ForgetSession(cfg.GetTerminal(), worktreePath)
	if err != nil {
		ui.LogWarn(fmt.Sprintf("agent-deck session not removed: %v", err))
		return
	}
	if removed {
		ui.LogSuccess("Removed agent-deck session")
	}
}

// openTab runs the agent command for workDir in terminal t and reports what
// happened: a new tab, the worktree's existing tab reused, or a switch to the
// tab where the agent already runs, in which case the command did not run.
//
// build makes the command from an agent. openTab passes it ag set up for t
// (see terminal.AgentFor) and readied by prepareLaunch, which may start
// Codex's remote-control daemon; printing build(ag) instead gives the plain command
// for the user to run themselves.
func openTab(t terminal.Terminal, workDir string, ag agent.Agent, build func(agent.Agent) string) error {
	outcome, err := t.OpenTab(workDir, build(prepareLaunch(terminal.AgentFor(t, ag), workDir)))
	if err != nil {
		return fmt.Errorf("opening %s %s: %w", t.Name(), t.Unit(), err)
	}
	msg := terminal.Describe(t, outcome)
	if outcome == terminal.AlreadyRunning {
		ui.LogWarn(msg)
	} else {
		ui.LogSuccess(msg)
	}
	return nil
}
