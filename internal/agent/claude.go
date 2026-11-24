package agent

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mgreau/zen/internal/gitignore"
	"github.com/mgreau/zen/internal/session"
)

// claudeAgent drives Anthropic's Claude Code CLI. Session discovery and token
// parsing delegate to the internal/session package, which implements Claude's
// per-project ~/.claude/projects/<encoded-path>/*.jsonl layout.
type claudeAgent struct {
	bin           string
	stack         *Stack
	settings      string // extra settings JSON for --settings; empty for none
	remoteControl bool
}

func (a *claudeAgent) Kind() Kind  { return Claude }
func (a *claudeAgent) Bin() string { return a.bin }

func (a *claudeAgent) WithStack(st *Stack) Agent {
	c := *a
	c.stack = st
	return &c
}

// PrepareLaunch has nothing to do: --remote-control is a plain flag.
func (a *claudeAgent) PrepareLaunch(string) (Agent, error) { return a, nil }

func (a *claudeAgent) NeedsLaunchPrep() bool { return false }

// command returns the claude invocation every command starts with.
func (a *claudeAgent) command() string {
	cmd := a.stack.launchPrefix(a.bin)
	if a.settings == "" {
		return cmd
	}
	return cmd + " --settings " + shellQuote(a.settings)
}

func (a *claudeAgent) StartCommand(prompt, model string) string {
	return a.startCommand(quotedPrompt(prompt), model)
}

func (a *claudeAgent) StartCommandFromFile(path, model string) string {
	return a.startCommand(promptFromFile(path), model)
}

// startCommand takes the prompt as a shell word that is already quoted, or
// "" for none.
func (a *claudeAgent) startCommand(promptWord, model string) string {
	cmd := a.command()
	if model != "" {
		cmd += " --model " + shellQuote(model)
	}
	if promptWord != "" {
		cmd += " " + promptWord
	}
	return cmd + a.remoteControlFlag()
}

func (a *claudeAgent) ResumeCommand(sessionID, model string) string {
	cmd := a.command()
	if model != "" {
		cmd += " --model " + shellQuote(model)
	}
	return cmd + " --resume " + shellQuote(sessionID) + a.remoteControlFlag()
}

// remoteControlFlag is appended last: --remote-control takes an optional
// session name, so placed before the prompt it would swallow the prompt as
// that name and start an empty session.
func (a *claudeAgent) remoteControlFlag() string {
	if a.remoteControl {
		return " --remote-control"
	}
	return ""
}

// ContextFile is CLAUDE.local.md so the repo's own CLAUDE.md is never touched.
func (a *claudeAgent) ContextFile() string { return claudeContextFile }

func (a *claudeAgent) InjectContext(worktreePath, rendered string) (string, error) {
	ref := a.ContextFile()
	outPath := filepath.Join(worktreePath, ref)
	sentinel := filepath.Join(worktreePath, claudeContextSentinel)
	if err := os.MkdirAll(filepath.Dir(sentinel), 0o755); err != nil {
		return "", fmt.Errorf("creating Claude context marker directory: %w", err)
	}
	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		return "", fmt.Errorf("writing Claude context marker: %w", err)
	}
	if err := os.WriteFile(outPath, []byte(rendered), 0o644); err != nil {
		_ = os.Remove(sentinel)
		return "", fmt.Errorf("writing %s: %w", outPath, err)
	}
	gitignore.EnsureExcluded(worktreePath, ".zen/")
	return ref, nil
}

// ContextPresent is true once CLAUDE.local.md exists. The repo's own CLAUDE.md
// is a separate file and never satisfies this check, but a repo that commits a
// CLAUDE.local.md (unusual — the file is meant to be local) is treated as
// already-injected.
func (a *claudeAgent) ContextPresent(worktreePath string) bool {
	_, err := os.Stat(filepath.Join(worktreePath, a.ContextFile()))
	return err == nil
}

// ReviewPrompt uses the installed /review-pr slash command. Claude reads
// CLAUDE.local.md automatically, so the prompt need not reference it.
func (a *claudeAgent) ReviewPrompt(string) string { return "/review-pr" }

func (a *claudeAgent) PromptsDir() string {
	return filepath.Join(os.Getenv("HOME"), ".claude", "commands")
}

func (a *claudeAgent) EnsurePrompt(name string, content []byte) (bool, error) {
	return ensurePromptFile(a.PromptsDir(), name, content)
}

func (a *claudeAgent) FindSessions(worktreePath string) ([]session.Session, error) {
	return session.FindSessions(worktreePath)
}

func (a *claudeAgent) ParseTokensTail(path string) (string, session.TokenUsage, error) {
	return session.ParseSessionDetailTail(path)
}

func (a *claudeAgent) ParseTokensFull(path string) (string, session.TokenUsage, error) {
	return session.ParseSessionDetailFull(path)
}

// CleanSessions removes the worktree's sessions file by file, with their
// sidecar directories. The project directory can be shared with another
// path (the name is lossy) and holds other state such as memory, so it is
// removed only once nothing is left in it. A session with no recorded cwd
// yet could belong to the other path, so it is left alone.
func (a *claudeAgent) CleanSessions(worktreePath string) (int, error) {
	sessions, _ := session.FindSessions(worktreePath)
	removed := 0
	for _, s := range sessions {
		if cwd, err := session.SessionCwd(s.Path); err != nil || cwd == "" {
			continue
		}
		if err := os.Remove(s.Path); err != nil && !os.IsNotExist(err) {
			return removed, err
		}
		if err := os.RemoveAll(filepath.Join(filepath.Dir(s.Path), s.ID)); err != nil {
			return removed, err
		}
		removed++
	}
	if dir := session.ProjectDir(worktreePath); dir != "" {
		_ = os.Remove(dir) // fails, harmlessly, unless empty
	}
	return removed, nil
}

func (a *claudeAgent) IsProcessRunning(sessionID, worktreePath string) bool {
	return session.IsProcessRunningInWorktree(filepath.Base(a.bin), sessionID, worktreePath)
}

func (a *claudeAgent) ShortenModel(model string) string {
	return session.ShortenModel(model)
}
