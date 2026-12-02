package agent

import "strings"

// AgentPlaceholder is the argument a stack command uses for the kind of the
// agent zen is launching ("claude" or "codex").
const AgentPlaceholder = "{agent}"

// Stack is a launcher command that stands in for the agent binary when zen
// starts or resumes a session. It brings its own harness and plugins and
// passes every argument that follows it through to the harness.
type Stack struct {
	// Launcher is the resolved path of the stack executable.
	Launcher string
	// Args follow Launcher and precede the agent's own arguments. An
	// argument equal to AgentPlaceholder becomes the agent's kind.
	Args []string
	// Dir is exported as AGENT_STACKS_DIR so the stack stages its plugins
	// outside the worktree. Staging inside the worktree would leave files that
	// zen's removal check treats as local changes.
	Dir string
}

// launchPrefix returns the command word(s) that start the agent: bin for a
// nil Stack, otherwise the stack launcher and its arguments with its staging
// directory.
func (s *Stack) launchPrefix(kind Kind, bin string) string {
	if s == nil || s.Launcher == "" {
		return bin
	}
	var b strings.Builder
	b.WriteString("AGENT_STACKS_DIR=" + shellQuote(s.Dir) + " " + shellQuote(s.Launcher))
	for _, arg := range s.Args {
		if arg == AgentPlaceholder {
			arg = string(kind)
		}
		b.WriteString(" " + shellQuote(arg))
	}
	return b.String()
}
