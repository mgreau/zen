package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/gitrepo"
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
	Short: "Create a new feature worktree and open in iTerm2",
	Long: `Create a new feature worktree from origin/main and open it in a new iTerm2 tab.

The branch will be prefixed with mgreau/ per naming convention. The branch
name must be a single path segment: no "/", whitespace, or leading "-".
Optionally provide a context string to use as the initial Claude prompt.`,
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
	workNewNoITerm  bool
	workNewModel    string
	workDeleteForce bool
	workDeleteKeep  bool
)

func init() {
	workNewCmd.Flags().BoolVar(&workNewNoITerm, "no-terminal", false, "Create worktree only, don't open terminal tab")
	workNewCmd.Flags().StringVarP(&workNewModel, "model", "m", "", "Model to use (agent-specific, e.g. opus or gpt-5-codex)")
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

	// Resolve the agent first: a bad --agent must fail before anything is
	// created, or a retry hits "worktree already exists".
	ag, err := resolveAgent()
	if err != nil {
		return err
	}

	// Validate repo exists in config. On first use from inside an
	// unregistered clone whose name matches, offer to register it.
	basePath := cfg.RepoBasePath(repo)
	if basePath == "" {
		if info, err := gitrepo.Detect("."); err == nil && info.Short == repo && offerRegisterRepo(info) {
			basePath = cfg.RepoBasePath(repo)
		}
	}
	if basePath == "" {
		return fmt.Errorf("unknown repo %q — run 'zen repo add' from its clone, or check ~/.zen/config.yaml", repo)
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
