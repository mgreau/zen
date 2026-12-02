package terminal

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/agentdeck/agentdecktest"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/tmux"
)

func TestNewTerminal(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantName string
		wantErr  bool
	}{
		{"iterm explicit", "iterm", "iTerm2", false},
		{"ghostty", "ghostty", "Ghostty", false},
		{"kitty", "kitty", "kitty", false},
		{"macos", "macos", "Terminal", false},
		{"tmux", "tmux", "tmux", false},
		{"agent-deck", "agent-deck", "agent-deck", false},
		{"empty is invalid", "", "", true},
		{"invalid terminal", "invalid", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			term, err := NewTerminal(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("NewTerminal(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
				return
			}
			if err != nil {
				return
			}
			if got := term.Name(); got != tt.wantName {
				t.Errorf("NewTerminal(%q).Name() = %q, want %q", tt.input, got, tt.wantName)
			}
		})
	}
}

func TestITermTerminalName(t *testing.T) {
	term := &ITermTerminal{}
	if got := term.Name(); got != "iTerm2" {
		t.Errorf("ITermTerminal.Name() = %q, want %q", got, "iTerm2")
	}
}

func TestGhosttyTerminalName(t *testing.T) {
	term := &GhosttyTerminal{}
	if got := term.Name(); got != "Ghostty" {
		t.Errorf("GhosttyTerminal.Name() = %q, want %q", got, "Ghostty")
	}
}

func TestKittyTerminalName(t *testing.T) {
	term := &KittyTerminal{}
	if got := term.Name(); got != "kitty" {
		t.Errorf("KittyTerminal.Name() = %q, want %q", got, "kitty")
	}
}

func TestMacOSTerminalName(t *testing.T) {
	term := &MacOSTerminal{}
	if got := term.Name(); got != "Terminal" {
		t.Errorf("MacOSTerminal.Name() = %q, want %q", got, "Terminal")
	}
}

func TestForgetSession(t *testing.T) {
	calls := agentdecktest.Install(t, "/src/zen-pr-32")

	for _, other := range []string{"iterm", "ghostty", "kitty", "macos", "tmux"} {
		if removed, err := ForgetSession(other, "/src/zen-pr-32"); err != nil || removed {
			t.Errorf("ForgetSession(%q) = %v, %v; want a no-op", other, removed, err)
		}
	}
	if got := calls(); got != nil {
		t.Fatalf("non-agent-deck terminals called agent-deck: %q", got)
	}

	removed, err := ForgetSession("agent-deck", "/src/zen-pr-32")
	if err != nil || !removed {
		t.Fatalf("ForgetSession(agent-deck) = %v, %v; want true, nil", removed, err)
	}
	if got := calls(); !reflect.DeepEqual(got, agentdecktest.Removed) {
		t.Errorf("agent-deck calls = %q, want %q", got, agentdecktest.Removed)
	}
}

func TestDescribe(t *testing.T) {
	tmux := &TmuxTerminal{}
	tests := []struct {
		term Terminal
		o    Outcome
		want string
	}{
		{&ITermTerminal{}, Opened, "iTerm2 tab opened"},
		{tmux, Opened, "tmux window opened"},
		{tmux, Reused, "Started in the worktree's existing tmux window"},
		{tmux, AlreadyRunning, "The agent is already running in the worktree's tmux window: switched to it"},
	}
	for _, tt := range tests {
		if got := Describe(tt.term, tt.o); got != tt.want {
			t.Errorf("Describe(%s, %d) = %q, want %q", tt.term.Name(), tt.o, got, tt.want)
		}
	}
}

func TestAgentFor(t *testing.T) {
	ag := agent.New(agent.Claude, "claude")
	if got := AgentFor(&TmuxTerminal{}, ag, config.NotifyConfig{}).StartCommand("", ""); !strings.Contains(got, "--settings") {
		t.Errorf("tmux: %q, want the status hooks", got)
	}
	// Off unless set: zen's notifications replace Claude's own.
	if got := AgentFor(&TmuxTerminal{}, ag, config.NotifyConfig{}).StartCommand("", ""); strings.Contains(got, "hook notify") {
		t.Errorf("tmux with notify.terminal unset: %q, want no notify hook", got)
	}
	on := true
	if got := AgentFor(&TmuxTerminal{}, ag, config.NotifyConfig{Terminal: &on}).StartCommand("", ""); !strings.Contains(got, "hook notify") {
		t.Errorf("tmux with notify.terminal on: %q, want the notify hook", got)
	}
	if got := AgentFor(&ITermTerminal{}, ag, config.NotifyConfig{}).StartCommand("", ""); got != "claude" {
		t.Errorf("iTerm: %q, want no hooks", got)
	}
}

func TestUnit(t *testing.T) {
	for typ, want := range map[string]string{
		"iterm": "tab", "macos": "tab", "ghostty": "window", "kitty": "window",
		"tmux": "window", "agent-deck": "session",
	} {
		term, err := NewTerminal(typ)
		if err != nil {
			t.Fatal(err)
		}
		if got := term.Unit(); got != want {
			t.Errorf("%s: Unit() = %q, want %q", typ, got, want)
		}
	}
}

func TestTmuxOutcome(t *testing.T) {
	boom := errors.New("boom")
	for _, tt := range []struct {
		in   tmux.Outcome
		want Outcome
	}{
		{tmux.NewWindow, Opened}, {tmux.Reused, Reused}, {tmux.AlreadyRunning, AlreadyRunning},
	} {
		if got, err := tmuxOutcome(tt.in, boom); got != tt.want || err != boom {
			t.Errorf("tmuxOutcome(%d) = %d, %v; want %d, %v", tt.in, got, err, tt.want, boom)
		}
	}
	if got, err := opened(nil); got != Opened || err != nil {
		t.Errorf("opened(nil) = %d, %v", got, err)
	}
}

// Outside tmux, opening fails with ErrNotInTmux, in the foreground and the
// background alike.
func TestTmuxTerminalOutsideTmux(t *testing.T) {
	t.Setenv("TMUX", "")
	term := &TmuxTerminal{}
	if _, err := term.OpenTab("/w", "claude"); !errors.Is(err, tmux.ErrNotInTmux) {
		t.Errorf("OpenTab outside tmux: %v, want ErrNotInTmux", err)
	}
	if _, err := OpenInBackground(term, "/w", "claude"); !errors.Is(err, tmux.ErrNotInTmux) {
		t.Errorf("OpenInBackground outside tmux: %v, want ErrNotInTmux", err)
	}
}

// fakeTerminal records OpenTab calls and has no background opener.
type fakeTerminal struct {
	ITermTerminal
	opened  []string
	outcome Outcome
	err     error
}

func (f *fakeTerminal) OpenTab(workDir, command string) (Outcome, error) {
	f.opened = append(f.opened, workDir+" "+command)
	return f.outcome, f.err
}

func TestOpenInBackgroundFallsBack(t *testing.T) {
	f := &fakeTerminal{outcome: Reused}
	got, err := OpenInBackground(f, "/w", "claude")
	if err != nil || got != Reused || !reflect.DeepEqual(f.opened, []string{"/w claude"}) {
		t.Errorf("OpenInBackground = %d, %v, opened %q; want OpenTab called once", got, err, f.opened)
	}
}
