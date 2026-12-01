package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/terminal"
	"github.com/mgreau/zen/internal/ui"
	wt "github.com/mgreau/zen/internal/worktree"
	"github.com/spf13/cobra"
)

var workCmd = &cobra.Command{
	Use:   "work",
	Short: "Show feature work in progress",
	RunE:  runWork,
}

var workNewCmd = &cobra.Command{
	Use:   "new <repo> <branch> [context]",
	Short: "Create a new feature worktree and open it in a terminal",
	Long: `Create a new feature worktree from origin/main and open the agent in it, in a
new tab or window of the configured terminal.

The branch is prefixed with branch_prefix from ~/.zen/config.yaml, or with
your git user.name when that is unset. The branch name must be a single
path segment: no "/", whitespace, or leading "-".

Optionally give the agent's initial prompt, either as the context argument
or with --context-file. Use --context-file for a long prompt such as a
hand-off: zen copies the file into the worktree (.zen/INITIAL_PROMPT.md) and
the agent reads it from there, so the prompt never goes on the command line
that opens the terminal.`,
	Args: cobra.RangeArgs(2, 3),
	RunE: runWorkNew,
}

var workDeleteCmd = &cobra.Command{
	Use:   "delete <name>",
	Short: "Delete a feature worktree by name or path",
	Long: `Delete a feature worktree and its agent session files.

Session files are kept instead when keep_sessions_on_delete is true in config
or --keep-sessions is given.

Accepts a worktree name (e.g., mono-factory-v2-agentic) or full path.
Shows a summary of what will be removed or kept before confirming.`,
	Args: cobra.ExactArgs(1),
	RunE: runWorkDelete,
}

var workResumeCmd = &cobra.Command{
	Use:   "resume <name>",
	Short: "Resume a feature work session in a new iTerm2 tab",
	Args:  cobra.ExactArgs(1),
	RunE:  runWorkResume,
}

var (
	workNewNoITerm     bool
	workNewModel       string
	workNewContextFile string
	workDeleteForce    bool
	workDeleteKeep     bool
)

func init() {
	workNewCmd.Flags().BoolVar(&workNewNoITerm, "no-terminal", false, "Create worktree only, don't open terminal tab")
	workNewCmd.Flags().StringVarP(&workNewModel, "model", "m", "", "Model to use (agent-specific, e.g. opus or gpt-5-codex)")
	workNewCmd.Flags().StringVar(&workNewContextFile, "context-file", "", "Read the agent's initial prompt from this file (instead of the context argument)")
	addAgentFlag(workNewCmd)
	addStackFlag(workNewCmd)
	workDeleteCmd.Flags().BoolVarP(&workDeleteForce, "force", "f", false, "Skip confirmation")
	workDeleteCmd.Flags().BoolVar(&workDeleteKeep, "keep-sessions", false, "Keep agent session files (overrides config when set)")
	addResumeFlags(workResumeCmd)
	workCmd.AddCommand(workNewCmd)
	workCmd.AddCommand(workDeleteCmd)
	workCmd.AddCommand(workResumeCmd)
	rootCmd.AddCommand(workCmd)
}

// WorkEntry holds enriched feature work data for JSON output.
type WorkEntry struct {
	wt.Worktree
	HasSession bool `json:"has_active_session"`
}

func runWork(cmd *cobra.Command, args []string) error {
	ensureImportPrompt()
	wts, err := wt.ListAll(cfg)
	if err != nil {
		return fmt.Errorf("listing worktrees: %w", err)
	}

	ag, err := resolveAgent()
	if err != nil {
		return err
	}

	var features []wt.Worktree
	for _, w := range wts {
		if w.Type == wt.TypeFeature {
			features = append(features, w)
		}
	}

	if jsonFlag {
		var entries []WorkEntry
		for _, f := range features {
			entries = append(entries, WorkEntry{
				Worktree:   f,
				HasSession: hasAgentSession(ag, f.Path),
			})
		}
		printJSON(entries)
		return nil
	}

	// Human-readable output
	fmt.Println()
	fmt.Println(ui.BoldText("Feature Work"))
	fmt.Println("═══════════════════════════════════════════════════════════════")
	fmt.Println()

	if len(features) == 0 {
		fmt.Println("No feature worktrees found.")
		return nil
	}

	fmt.Printf("%-12s %-45s %s\n", "Repo", "Name", "Session")
	fmt.Printf("%-12s %-45s %s\n", "────────────", "─────────────────────────────────────────────", "───────")

	home := homeDir()
	for _, f := range features {
		sessionIndicator := ""
		if hasAgentSession(ag, f.Path) {
			sessionIndicator = ui.GreenText("●")
		}

		fmt.Printf("%-12s %-45s %s\n", f.Repo, ui.Truncate(f.Name, 43), sessionIndicator)
		fmt.Printf("             %s\n", ui.DimText(ui.ShortenHome(f.Path, home)))
	}

	fmt.Println()
	ui.Hint(fmt.Sprintf("● = Active %s session", ag.Kind()))
	fmt.Println()
	return nil
}

// validateWorkBranch rejects names that would not map to one worktree
// directory. The directory is "<repo>-<branch>" under either
// worktree_layout, so a "/" would create a nested directory that discovery
// then lists under its last path element.
func validateWorkBranch(branch string) error {
	if branch == "" || strings.HasPrefix(branch, "-") || strings.Contains(branch, "/") || strings.ContainsFunc(branch, unicode.IsSpace) {
		return fmt.Errorf("invalid branch name %q: use a single path segment without \"/\", whitespace, or a leading \"-\"", branch)
	}
	return nil
}

// maxContextFileBytes caps a --context-file. The agent gets the file as one
// argument ("$(cat file)"), and Linux refuses a single argument over 128 KiB
// when the shell execs the agent ("Argument list too long"), after the
// worktree already exists. 100 KiB leaves room for the rest of the command.
const maxContextFileBytes = 100 << 10

// readContextFile reads a --context-file, rejecting an empty or oversized one.
func readContextFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading --context-file: %w", err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil, fmt.Errorf("--context-file %s is empty", path)
	}
	if len(data) > maxContextFileBytes {
		return nil, fmt.Errorf("--context-file %s is %s, over the %s limit (the agent takes the prompt as one command-line argument); shorten it", path, humanSize(int64(len(data))), humanSize(maxContextFileBytes))
	}
	return data, nil
}

func runWorkNew(cmd *cobra.Command, args []string) error {
	repo := args[0]
	branch := args[1]
	if err := validateWorkBranch(branch); err != nil {
		return err
	}
	context := ""
	if len(args) == 3 {
		context = args[2]
	}
	// Read the context file before creating anything, so a bad path fails
	// before a retry would hit "worktree already exists".
	var contextFromFile []byte
	if workNewContextFile != "" {
		if context != "" {
			return fmt.Errorf("give the initial prompt as the context argument or with --context-file, not both")
		}
		data, err := readContextFile(workNewContextFile)
		if err != nil {
			return err
		}
		contextFromFile = data
	}

	// Resolve the agent first: a bad --agent must fail before anything is
	// created, or a retry hits "worktree already exists".
	ag, err := resolveAgent()
	if err != nil {
		return err
	}
	ensureImportPrompt()

	// Validate repo exists in config
	basePath := cfg.RepoBasePath(repo)
	if basePath == "" {
		names := cfg.RepoNames()
		sort.Strings(names)
		return fmt.Errorf("unknown repo %q (configured: %s) — check ~/.zen/config.yaml", repo, strings.Join(names, ", "))
	}

	// Construct paths
	originPath := filepath.Join(basePath, repo)
	worktreeName := fmt.Sprintf("%s-%s", repo, branch)
	worktreePath := wt.Resolve(cfg, repo, worktreeName)
	prefix := cfg.GetBranchPrefix()
	var gitBranch string
	if prefix != "" {
		gitBranch = fmt.Sprintf("%s/%s", prefix, branch)
	} else {
		gitBranch = branch
	}

	// Check if worktree already exists
	if _, err := os.Stat(worktreePath); err == nil {
		return fmt.Errorf("worktree already exists: %s\n  Resume with: zen work resume %s", worktreePath, branch)
	}

	stack, err := resolveStack(config.WorkStack, repo)
	if err != nil {
		return err
	}

	ui.LogInfo(fmt.Sprintf("Fetching origin/main in %s...", repo))
	ui.LogInfo(fmt.Sprintf("Creating worktree %s (branch %s)...", worktreeName, gitBranch))
	if err := wt.CreateFromMain(originPath, worktreePath, worktreeName, gitBranch); err != nil {
		return err
	}

	home := homeDir()
	shortPath := ui.ShortenHome(worktreePath, home)

	fmt.Println()
	ui.LogSuccess(fmt.Sprintf("Created worktree: %s", shortPath))
	fmt.Printf("  Branch: %s\n", ui.CyanText(gitBranch))

	if workNewModel != "" {
		fmt.Printf("  Model:  %s\n", ui.CyanText(workNewModel))
	}

	printStack(stack)
	launchCmd := func(a agent.Agent) string { return stack.Apply(a, worktreePath).StartCommand(context, workNewModel) }
	if contextFromFile != nil {
		promptPath, err := agent.StageInitialPrompt(worktreePath, contextFromFile)
		if err != nil {
			return err
		}
		fmt.Printf("  Prompt: %s\n", ui.ShortenHome(promptPath, home))
		launchCmd = func(a agent.Agent) string {
			return stack.Apply(a, worktreePath).StartCommandFromFile(promptPath, workNewModel)
		}
	}

	if workNewNoITerm {
		fmt.Println()
		fmt.Println(ui.BoldText("Open manually:"))
		fmt.Printf("  cd %s && %s\n", worktreePath, launchCmd(ag))
		return nil
	}

	// Open terminal tab
	term, err := terminal.NewTerminal(cfg.GetTerminal())
	if err != nil {
		return err
	}

	if err := openTab(term, worktreePath, ag, launchCmd); err != nil {
		return err
	}
	fmt.Println()
	return nil
}

func runWorkDelete(cmd *cobra.Command, args []string) error {
	target := args[0]

	// Find matching worktree by name first, then by path
	wts, err := wt.ListAll(cfg)
	if err != nil {
		return fmt.Errorf("listing worktrees: %w", err)
	}

	var match *wt.Worktree
	for _, w := range wts {
		if w.Name == target {
			w := w
			match = &w
			break
		}
	}
	if match == nil {
		// Try absolute path match
		absTarget := target
		if !filepath.IsAbs(absTarget) {
			if abs, err := filepath.Abs(absTarget); err == nil {
				absTarget = abs
			}
		}
		for _, w := range wts {
			if w.Path == absTarget {
				w := w
				match = &w
				break
			}
		}
	}

	if match == nil {
		return fmt.Errorf("no worktree found matching %q", target)
	}

	home := homeDir()
	shortPath := ui.ShortenHome(match.Path, home)

	keepSessions := cfg.KeepSessionsOnDelete
	if cmd.Flags().Changed("keep-sessions") {
		keepSessions = workDeleteKeep
	}

	// Find sessions from every agent, not just the configured one: an
	// imported worktree can hold a Claude session even when configured for Codex.
	type agentSessions struct {
		ag agent.Agent
		n  int
	}
	var owners []agentSessions
	total := 0
	var size int64
	for _, kind := range agent.AllKinds() {
		a := cfg.NewAgent(string(kind))
		s, _ := a.FindSessions(match.Path)
		if len(s) == 0 {
			continue
		}
		owners = append(owners, agentSessions{a, len(s)})
		total += len(s)
		for _, one := range s {
			size += one.Size
		}
	}
	age := ""
	if days, err := wt.AgeDays(match.Path); err == nil {
		if days == 0 {
			if hours, herr := wt.AgeHours(match.Path); herr == nil {
				age = fmt.Sprintf("%dh", hours)
			}
		} else {
			age = fmt.Sprintf("%dd", days)
		}
	}

	// Show summary
	fmt.Println()
	fmt.Printf("  Worktree:  %s\n", ui.CyanText(match.Name))
	fmt.Printf("  Branch:    %s\n", match.Branch)
	fmt.Printf("  Path:      %s\n", shortPath)
	if age != "" {
		fmt.Printf("  Age:       %s\n", age)
	}
	if total > 0 {
		var suffix string
		if keepSessions {
			suffix = " (kept)"
		}
		fmt.Printf("  Sessions:  %d (%s)%s\n", total, humanSize(size), suffix)
	}
	fmt.Println()

	if !workDeleteForce {
		fmt.Print("  Delete? [y/N]: ")
		var resp string
		fmt.Scanln(&resp)
		if resp != "y" && resp != "Y" {
			fmt.Println("  Cancelled.")
			return nil
		}
		fmt.Println()
	}

	// Remove git worktree
	basePath := cfg.RepoBasePath(match.Repo)
	originPath := filepath.Join(basePath, match.Repo)

	if err := wt.Remove(originPath, match.Path); err != nil {
		return err
	}
	ui.LogSuccess("Removed worktree")
	forgetTerminalSession(match.Path)

	// Keep or clean session files consistently across all agents.
	if !keepSessions {
		for _, o := range owners {
			if removed, err := o.ag.CleanSessions(match.Path); err != nil {
				fmt.Printf("  %s clean %s session files: %v\n", ui.YellowText("Warning:"), o.ag.Kind(), err)
			} else if removed > 0 {
				ui.LogSuccess(fmt.Sprintf("Cleaned %d %s session file(s)", removed, o.ag.Kind()))
			}
		}
	}

	fmt.Println()
	return nil
}
