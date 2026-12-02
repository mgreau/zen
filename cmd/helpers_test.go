package cmd

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/agentdeck/agentdecktest"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/terminal"
)

func TestForgetTerminalSession(t *testing.T) {
	orig := cfg
	t.Cleanup(func() { cfg = orig })

	calls := agentdecktest.Install(t, "/src/zen-pr-32")

	cfg = &config.Config{Terminal: "iterm"}
	forgetTerminalSession("/src/zen-pr-32")
	if got := calls(); got != nil {
		t.Fatalf("terminal iterm called agent-deck: %q", got)
	}

	cfg = &config.Config{Terminal: "agent-deck"}
	forgetTerminalSession("/src/zen-pr-32")
	if got := calls(); !reflect.DeepEqual(got, agentdecktest.Removed) {
		t.Errorf("agent-deck calls = %q, want %q", got, agentdecktest.Removed)
	}
}

// fakeTerm is a terminal.Terminal that records the command it was asked to run.
type fakeTerm struct {
	terminal.ITermTerminal
	command string
	outcome terminal.Outcome
	err     error
}

func (f *fakeTerm) OpenTab(_, command string) (terminal.Outcome, error) {
	f.command = command
	return f.outcome, f.err
}

func TestOpenTab(t *testing.T) {
	orig := cfg
	t.Cleanup(func() { cfg = orig })
	cfg = &config.Config{}

	ag := agent.New(agent.Claude, "claude")
	build := func(a agent.Agent) string { return a.StartCommand("hi", "") }

	for _, o := range []terminal.Outcome{terminal.Opened, terminal.Reused, terminal.AlreadyRunning} {
		f := &fakeTerm{outcome: o}
		if err := openTab(f, "/w", ag, build); err != nil {
			t.Errorf("outcome %d: %v", o, err)
		}
		if !strings.HasPrefix(f.command, "claude") {
			t.Errorf("command = %q, want the claude command", f.command)
		}
	}

	f := &fakeTerm{err: errors.New("boom")}
	if err := openTab(f, "/w", ag, build); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("openTab with a failing terminal = %v, want the terminal's error", err)
	}
}
