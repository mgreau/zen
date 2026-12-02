package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mgreau/zen/internal/agent"
)

// StackMode selects which stack keys apply to a session.
type StackMode int

const (
	// ReviewStack is a PR review session: review_stack is consulted before stack.
	ReviewStack StackMode = iota
	// WorkStack is a feature work session: only stack is consulted.
	WorkStack
)

// StackRef is a resolved agent stack: the configured value, where it came
// from, and the command it names.
type StackRef struct {
	Value    string   // as configured or passed, e.g. "~/stacks/review"
	Source   string   // "--stack", or the config key that supplied Value
	Launcher string   // absolute path of the executable
	Args     []string // arguments that follow Launcher, ahead of the agent's own
}

// StackError reports a configured stack that cannot run, naming the value
// and the flag or config key it came from.
type StackError struct {
	Value  string // as configured or passed
	Source string // "--stack", or the config key that supplied Value
	Err    error  // why it cannot run
}

func (e *StackError) Error() string {
	return fmt.Sprintf("stack %q (from %s): %v", e.Value, e.Source, e.Err)
}

func (e *StackError) Unwrap() error { return e.Err }

// StacksDir is where a worktree's stack stages its plugins, outside the
// worktree so they never count as local changes there.
func StacksDir(worktreePath string) string {
	return filepath.Join(Dir(), "stacks", filepath.Base(worktreePath))
}

// ResolveStack picks the stack for a session and checks that it can run. flag
// is the --stack value, which beats every config key. It returns nil, nil when
// nothing is configured.
//
// Review: flag, repos.<repo>.review_stack, repos.<repo>.stack, review_stack,
// stack. Work: flag, repos.<repo>.stack, stack.
func (c *Config) ResolveStack(mode StackMode, repo, flag string) (*StackRef, error) {
	rc := c.Repos[repo]
	type candidate struct{ value, source string }
	cands := []candidate{{flag, "--stack"}}
	if mode == ReviewStack {
		cands = append(cands, candidate{rc.ReviewStack, fmt.Sprintf("repos.%s.review_stack", repo)})
	}
	cands = append(cands, candidate{rc.Stack, fmt.Sprintf("repos.%s.stack", repo)})
	if mode == ReviewStack {
		cands = append(cands, candidate{c.ReviewStack, "review_stack"})
	}
	cands = append(cands, candidate{c.Stack, "stack"})

	for _, cand := range cands {
		value := strings.TrimSpace(cand.value)
		if value == "" {
			continue
		}
		launcher, args, err := parseStack(value)
		if err != nil {
			return nil, &StackError{Value: value, Source: cand.source, Err: err}
		}
		return &StackRef{Value: value, Source: cand.source, Launcher: launcher, Args: args}, nil
	}
	return nil, nil
}

// Apply returns ag launching through the stack, staging plugins under
// StacksDir(worktreePath). A nil ref returns ag unchanged.
func (r *StackRef) Apply(ag agent.Agent, worktreePath string) agent.Agent {
	if r == nil {
		return ag
	}
	return ag.WithStack(&agent.Stack{Launcher: r.Launcher, Args: r.Args, Dir: StacksDir(worktreePath)})
}

// parseStack turns a stack value into an executable and its arguments.
//
// A value that names an executable as it stands is that executable, with no
// arguments, so a path containing spaces needs no quoting. Any other value is
// a command: it is split into words the way a shell would split it, the first
// word is resolved like a lone executable, and a leading "~" in a later word
// is expanded.
func parseStack(value string) (launcher string, args []string, err error) {
	launcher, wholeErr := findStackExecutable(value)
	if wholeErr == nil {
		return launcher, nil, nil
	}
	if !strings.ContainsAny(value, " \t\n'\"\\") {
		return "", nil, wholeErr
	}
	words, err := splitWords(value)
	if err != nil {
		return "", nil, err
	}
	if len(words) == 1 {
		// Quoting or escaping around a single word, such as a quoted path.
		launcher, err = findStackExecutable(words[0])
		return launcher, nil, err
	}
	launcher, err = findStackExecutable(words[0])
	if err != nil {
		return "", nil, fmt.Errorf("command %q: %w", words[0], err)
	}
	args = words[1:]
	for i, arg := range args {
		args[i] = expandTilde(arg)
	}
	return launcher, args, nil
}

// splitWords splits s into words on unquoted whitespace. Single quotes keep
// everything literal, double quotes allow \" and \\, and a backslash outside
// quotes keeps the next character. Nothing else a shell does applies: no
// variables, globs or substitutions.
func splitWords(s string) ([]string, error) {
	var (
		words  []string
		word   strings.Builder
		inWord bool
		quote  rune
	)
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\'):
				i++
				word.WriteRune(runes[i])
			default:
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == '\\':
			if i+1 == len(runes) {
				return nil, fmt.Errorf("ends with a backslash that escapes nothing")
			}
			i++
			word.WriteRune(runes[i])
			inWord = true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("has a %c quote that is never closed", quote)
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// expandTilde replaces a leading "~" or "~/" with the home directory.
func expandTilde(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		return filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(path, "~"))
	}
	return path
}

// findStackExecutable resolves value to an absolute executable path. A value
// containing a path separator or starting with "~" is a path (with "~"
// expanded); anything else is looked up on PATH.
func findStackExecutable(value string) (string, error) {
	if !strings.ContainsRune(value, filepath.Separator) && !strings.HasPrefix(value, "~") {
		found, err := exec.LookPath(value)
		if err != nil {
			return "", fmt.Errorf("not found on PATH")
		}
		return filepath.Abs(found)
	}

	path, err := filepath.Abs(expandTilde(value))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%s does not exist", path)
		}
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory, not an executable", path)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("%s is not executable", path)
	}
	return path, nil
}
