package cmd

import (
	"bufio"
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/tmux"
	"github.com/mgreau/zen/internal/ui"
	"github.com/mgreau/zen/internal/zenbin"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// EmbeddedCommands holds the embedded slash-command prompt files under
// commands/. Set by main.go before Execute().
var EmbeddedCommands fs.FS = embed.FS{}

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Create ~/.zen/config.yaml (interactive, or unattended with flags)",
	Long: `Create ~/.zen/config.yaml and install the agent's slash-command prompts.

With no flags, setup asks for each value on the terminal.

For unattended installs (machine provisioning, dotfiles, CI), pass the config
as flags or as a file and setup runs without prompting:

  zen setup --repo app=octo-sts/app:~/git/repo-octo-sts-app \
            --author mattmoor --author wlynch --terminal tmux

  zen setup --config-file ./zen-config.yaml     # or - to read stdin

A --repo value is [short=]owner/name:base_path; short defaults to name.

Unattended setup is idempotent. When ~/.zen/config.yaml already configures
zen the same way it is left alone (for --config-file, only an identical file
counts), and when it differs setup fails unless you pass --force. Setup from
flags writes only the values you give; everything else takes zen's
defaults. Prompts that are already installed are kept. The config is checked
with the same rules zen uses when it loads it, so a bad value fails the
install instead of the first zen command after it.`,
	Args: cobra.NoArgs,
	RunE: runSetup,
}

var setupTmuxCmd = &cobra.Command{
	Use:   "tmux",
	Short: "Add zen's settings to your tmux config",
	Long: `Adds a block of settings zen relies on to your tmux config (~/.tmux.conf, or
~/.config/tmux/tmux.conf if only that exists), and reloads it when run inside
tmux: focus tracking, so zen doesn't notify you about the window you're
looking at; a marker on windows whose agent waits on you; and prefix + W to
pick from them (replacing any W binding you already have). Running it again
updates the block and leaves the rest of the file alone.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return setupTmux(nil)
	},
}

var setupOpts setupOptions

func init() {
	f := setupCmd.Flags()
	f.BoolVar(&setupOpts.nonInteractive, "non-interactive", false, "Never prompt; fail if required values are missing")
	f.StringVar(&setupOpts.configFile, "config-file", "", "Install this config file (- reads stdin) instead of building one from flags")
	f.StringArrayVar(&setupOpts.repos, "repo", nil, "Repository as [short=]owner/name:base_path (repeatable)")
	f.StringSliceVar(&setupOpts.authors, "author", nil, "GitHub username for PR filtering (repeatable or comma-separated)")
	f.StringVar(&setupOpts.agent, "agent", "", `Coding agent: "claude" (default) or "codex"`)
	f.StringVar(&setupOpts.terminal, "terminal", "", `Terminal: "iterm", "ghostty", "kitty", "macos", or "tmux" (default: tmux inside tmux, else iterm)`)
	f.StringVar(&setupOpts.branchPrefix, "branch-prefix", "", "Prefix for feature branch names (default: git user.name)")
	f.BoolVar(&setupOpts.force, "force", false, "Overwrite an existing config that differs")
	f.BoolVar(&setupOpts.skipPrompts, "skip-prompts", false, "Do not install the agent's slash-command prompts")
	setupCmd.AddCommand(setupTmuxCmd)
	rootCmd.AddCommand(setupCmd)
}

// setupOptions are the flags of zen setup.
type setupOptions struct {
	nonInteractive bool
	configFile     string
	repos          []string
	authors        []string
	agent          string
	terminal       string
	branchPrefix   string
	force          bool
	skipPrompts    bool
}

// hasConfigFlags reports whether any flag that builds the config was given.
func (o setupOptions) hasConfigFlags() bool {
	return len(o.repos) > 0 || len(o.authors) > 0 || o.agent != "" || o.terminal != "" || o.branchPrefix != ""
}

// unattended reports whether setup runs without prompting.
func (o setupOptions) unattended() bool {
	return o.nonInteractive || o.configFile != "" || o.hasConfigFlags()
}

func runSetup(cmd *cobra.Command, args []string) error {
	if setupOpts.unattended() {
		return runUnattendedSetup(setupOpts, cmd.InOrStdin(), cmd.OutOrStdout())
	}
	return runInteractiveSetup(setupOpts)
}

// runUnattendedSetup writes the config described by opts without prompting.
func runUnattendedSetup(opts setupOptions, stdin io.Reader, out io.Writer) error {
	data, err := unattendedConfigData(opts, stdin)
	if err != nil {
		return err
	}

	if err := validateSetupConfig(data); err != nil {
		return err
	}
	parsed, err := config.ParseStrict(data)
	if err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}

	// A --config-file is installed exactly, so any byte change (comments
	// included) counts. A config built from flags counts as unchanged when it
	// configures zen the same way as the file already there, so re-running the
	// same install still succeeds after an upgrade adds config keys.
	var same func([]byte) bool
	if opts.configFile == "" {
		same = func(existing []byte) bool {
			old, err := config.Parse(existing)
			return err == nil && old.Equivalent(parsed)
		}
	}

	configPath := config.Path()
	wrote, err := writeConfig(configPath, data, opts.force, same)
	if err != nil {
		return err
	}
	if wrote {
		fmt.Fprintf(out, "Config written to %s\n", configPath)
	} else {
		fmt.Fprintf(out, "Config unchanged: %s\n", configPath)
	}
	if len(parsed.Authors) == 0 {
		fmt.Fprintln(out, "Note: no authors configured; the daemon will not create review worktrees on its own")
	}

	if opts.skipPrompts {
		return nil
	}
	ag := parsed.NewAgent("")
	installed, err := installPrompts(ag)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Installed %d new %s prompt(s) in %s\n", installed, ag.Kind(), ag.PromptsDir())
	return nil
}

// validateSetupConfig is the check every config setup writes must pass: a
// strict parse (unknown keys and extra documents fail, agent and terminal are
// checked as Load checks them) plus the repo rules in Config.ValidateRepos.
func validateSetupConfig(data []byte) error {
	parsed, err := config.ParseStrict(data)
	if err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	if err := parsed.ValidateRepos(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	return nil
}

// unattendedConfigData returns the config YAML to install: the --config-file
// contents as given (comments kept), or a config built from the flags.
func unattendedConfigData(opts setupOptions, stdin io.Reader) ([]byte, error) {
	if opts.configFile != "" {
		if opts.hasConfigFlags() {
			return nil, errors.New("--config-file cannot be combined with --repo, --author, --agent, --terminal, or --branch-prefix")
		}
		if opts.configFile == "-" {
			data, err := io.ReadAll(stdin)
			if err != nil {
				return nil, fmt.Errorf("reading config from stdin: %w", err)
			}
			return data, nil
		}
		data, err := os.ReadFile(opts.configFile)
		if err != nil {
			return nil, fmt.Errorf("reading config file: %w", err)
		}
		return data, nil
	}

	if len(opts.repos) == 0 {
		return nil, errors.New("unattended setup needs at least one --repo, or a --config-file")
	}
	repos := make(map[string]config.RepoConfig, len(opts.repos))
	for _, spec := range opts.repos {
		short, repo, err := parseRepoFlag(spec)
		if err != nil {
			return nil, err
		}
		if _, dup := repos[short]; dup {
			return nil, fmt.Errorf("--repo %q: short name %q given twice", spec, short)
		}
		repos[short] = repo
	}

	var authors []string
	for _, a := range opts.authors {
		if a = strings.TrimSpace(a); a != "" {
			authors = append(authors, a)
		}
	}

	// Write only what was given. Everything else takes zen's defaults when it
	// loads the config, so a later release that changes a default changes
	// this machine too, instead of the old value being pinned in the file.
	cfg := config.Config{
		Repos:        repos,
		Authors:      authors,
		Agent:        strings.ToLower(strings.TrimSpace(opts.agent)),
		Terminal:     strings.ToLower(strings.TrimSpace(opts.terminal)),
		BranchPrefix: strings.TrimSpace(opts.branchPrefix),
	}
	return marshalConfig(&cfg)
}

// marshalConfig renders cfg as YAML without the keys left at their zero value
// (empty strings and lists, false, 0, and sections with nothing set).
func marshalConfig(cfg *config.Config) ([]byte, error) {
	var doc yaml.Node
	if err := doc.Encode(cfg); err != nil {
		return nil, fmt.Errorf("marshalling config: %w", err)
	}
	pruneZero(&doc)
	data, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, fmt.Errorf("marshalling config: %w", err)
	}
	return data, nil
}

// pruneZero drops mapping entries whose value is a zero scalar or an empty
// sequence or mapping, recursively, and reports whether n is empty itself.
func pruneZero(n *yaml.Node) bool {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			pruneZero(c)
		}
		return false
	case yaml.MappingNode:
		kept := n.Content[:0]
		for i := 0; i+1 < len(n.Content); i += 2 {
			if !pruneZero(n.Content[i+1]) {
				kept = append(kept, n.Content[i], n.Content[i+1])
			}
		}
		n.Content = kept
		return len(n.Content) == 0
	case yaml.SequenceNode:
		return len(n.Content) == 0
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!null":
			return true
		case "!!str":
			return n.Value == ""
		case "!!bool":
			return n.Value == "false"
		case "!!int":
			return n.Value == "0"
		}
	}
	return false
}

// parseRepoFlag parses a --repo value, [short=]owner/name:base_path. The short
// name defaults to the repository name.
func parseRepoFlag(spec string) (string, config.RepoConfig, error) {
	rest := spec
	short := ""
	// A short name cannot contain "/", so an "=" after the owner/ belongs to
	// the base path rather than separating a short name.
	if before, after, ok := strings.Cut(spec, "="); ok && !strings.Contains(before, "/") {
		short, rest = strings.TrimSpace(before), after
		if short == "" {
			return "", config.RepoConfig{}, fmt.Errorf("--repo %q: empty short name before =", spec)
		}
	}
	fullName, basePath, ok := strings.Cut(rest, ":")
	fullName, basePath = strings.TrimSpace(fullName), strings.TrimSpace(basePath)
	if !ok || basePath == "" {
		return "", config.RepoConfig{}, fmt.Errorf("--repo %q: want [short=]owner/name:base_path", spec)
	}
	_, name, ok := strings.Cut(fullName, "/")
	if !ok || name == "" {
		return "", config.RepoConfig{}, fmt.Errorf("--repo %q: %q is not owner/name", spec, fullName)
	}
	if short == "" {
		short = name
	}
	return short, config.RepoConfig{FullName: fullName, BasePath: basePath}, nil
}

// newSetupConfig is the config setup writes, with the daemon defaults spelled
// out so they are visible to edit. An empty terminal is left unset so zen picks
// one when it runs (tmux inside a tmux session, iTerm otherwise).
func newSetupConfig(repos map[string]config.RepoConfig, authors []string, agentKind, terminal string) config.Config {
	return config.Config{
		Repos:        repos,
		Authors:      authors,
		PollInterval: "5m",
		Agent:        agentKind,
		ClaudeBin:    "claude",
		CodexBin:     "codex",
		Terminal:     terminal,
		Watch: config.WatchConfig{
			DispatchInterval:  "10s",
			CleanupInterval:   "1h",
			CleanupAfterMerge: "1h",
			Concurrency:       2,
			MaxRetries:        5,
		},
	}
}

// writeConfig writes data to path. An existing file with the same bytes, or
// one that same (if not nil) accepts, is left alone (wrote is false); any
// other existing file is replaced only when force is set. The write goes through a temporary file and a rename so
// a running daemon, which reloads config on every poll, never reads half a
// file. A symlinked config (stow, chezmoi, home-manager) is written through
// to its target, even one that does not exist yet, so the link survives, and
// a replaced file keeps its mode.
func writeConfig(path string, data []byte, force bool, same func(existing []byte) bool) (wrote bool, err error) {
	target, err := resolveSymlinks(path)
	if err != nil {
		return false, fmt.Errorf("resolving %s: %w", path, err)
	}
	mode := fs.FileMode(0o644)
	existing, err := os.ReadFile(target)
	switch {
	case err == nil:
		if bytes.Equal(existing, data) || (same != nil && same(existing)) {
			return false, nil
		}
		if !force {
			return false, fmt.Errorf("%s already exists with different content; pass --force to overwrite it", path)
		}
		if info, err := os.Stat(target); err == nil {
			mode = info.Mode().Perm()
		}
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("reading existing config: %w", err)
	}

	if err := replaceFile(target, data, mode); err != nil {
		if target != path {
			return false, fmt.Errorf("%s is a symlink to %s, which cannot be replaced (if another tool manages it, change its source instead): %w", path, target, err)
		}
		return false, err
	}
	return true, nil
}

// geteuid is os.Geteuid, replaceable in tests.
var geteuid = os.Geteuid

// resolveSymlinks follows path through any chain of symlinks to the file it
// names. Unlike filepath.EvalSymlinks it succeeds when the final target does
// not exist yet (a dotfiles link created before its source), returning where
// that target would be.
func resolveSymlinks(path string) (string, error) {
	p := path
	for range 40 {
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return p, nil
		}
		// Running as root, a link another user could have planted would let
		// them point root's write anywhere. Only follow links root owns.
		if geteuid() == 0 {
			if uid, ok := ownerUID(info); !ok || uid != 0 {
				return "", fmt.Errorf("refusing to follow %s as root: the symlink is not owned by root; run zen setup as the user who runs zen", p)
			}
		}
		link, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			// Resolve the link's own directory first so ".." in a relative
			// link means what it means to the kernel.
			dir, err := filepath.EvalSymlinks(filepath.Dir(p))
			if err != nil {
				return "", err
			}
			link = filepath.Join(dir, link)
		}
		p = link
	}
	return "", fmt.Errorf("too many levels of symbolic links")
}

// ownerUID returns the uid that owns the file info describes.
func ownerUID(info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// replaceFile atomically replaces path with data: it writes a temporary file
// in the same directory and renames it over path.
func replaceFile(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing config: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("writing config: %w", err)
	}
	// Flush before the rename, or a crash right after provisioning can leave
	// an empty config.yaml on some filesystems.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("writing config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	// Persist the rename too. Best effort: not every platform can sync a
	// directory, and the file itself is already on disk.
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// errStdinClosed is returned when interactive setup runs out of input, such
// as when a provisioning script runs zen setup without a terminal.
var errStdinClosed = errors.New("stdin closed before setup finished; for an unattended install pass --repo or --config-file (see zen setup --help)")

// runInteractiveSetup asks for each value on the terminal. --force skips the
// overwrite question and --skip-prompts skips installing prompts.
func runInteractiveSetup(opts setupOptions) error {
	scanner := bufio.NewScanner(os.Stdin)

	configPath := config.Path()

	fmt.Println()
	fmt.Println(ui.BoldText("Zen Setup"))
	fmt.Println("═══════════════════════════════════════════════════════════════")
	fmt.Println()
	fmt.Println("Prerequisites:")
	fmt.Println("  gh auth login         — authenticate GitHub CLI")
	fmt.Println("  a terminal emulator   — iTerm2, Ghostty, kitty, macOS Terminal, or tmux")
	fmt.Println("  claude or codex CLI   — the coding agent zen launches")
	fmt.Println()

	// Check for existing config
	if _, err := os.Stat(configPath); err == nil && !opts.force {
		fmt.Printf("Config already exists: %s\n", configPath)
		fmt.Print("Overwrite? [y/N]: ")
		answer, err := readLine(scanner)
		if err != nil {
			return err
		}
		if strings.ToLower(answer) != "y" {
			fmt.Println("Setup cancelled.")
			return nil
		}
		fmt.Println()
	}

	// Collect repos
	repoMap := make(map[string]config.RepoConfig)
	for {
		fmt.Println(ui.BoldText(fmt.Sprintf("Repository %d", len(repoMap)+1)))
		fmt.Println("───────────────────────────────────────────────────────────────")

		shortName, err := promptValid(scanner, "Short name (e.g. apko)", "apko", config.ValidateRepoShortName)
		if err != nil {
			return err
		}
		fullName, err := promptValid(scanner, "GitHub full name (e.g. chainguard-dev/apko)", "", config.ValidateRepoFullName)
		if err != nil {
			return err
		}
		basePath, err := promptRequired(scanner, "Base path for worktrees (e.g. ~/git/repo-apko)")
		if err != nil {
			return err
		}
		repoMap[shortName] = config.RepoConfig{FullName: fullName, BasePath: basePath}
		fmt.Println()

		fmt.Print("Add another repo? [y/N]: ")
		answer, err := readLine(scanner)
		if err != nil {
			return err
		}
		fmt.Println()
		if strings.ToLower(answer) != "y" {
			break
		}
	}

	// Collect authors
	fmt.Println("───────────────────────────────────────────────────────────────")
	authors, err := promptRequired(scanner, "GitHub username(s) for PR filtering (comma-separated)")
	if err != nil {
		return err
	}
	fmt.Println()

	// Choose the coding agent
	agentChoice, err := prompt(scanner, "Coding agent (claude or codex)", "claude")
	if err != nil {
		return err
	}
	agentChoice = strings.ToLower(agentChoice)
	if agentChoice != "claude" && agentChoice != "codex" {
		fmt.Printf("  Unknown agent %q, defaulting to claude\n", agentChoice)
		agentChoice = "claude"
	}
	fmt.Println()

	defaultTerminal := "iterm"
	if os.Getenv("TMUX") != "" {
		defaultTerminal = "tmux"
	}
	terminalChoice, err := prompt(scanner, "Terminal (iterm, ghostty, kitty, macos, or tmux)", defaultTerminal)
	if err != nil {
		return err
	}
	terminalChoice = strings.ToLower(terminalChoice)
	switch terminalChoice {
	case "iterm", "ghostty", "kitty", "macos", "tmux":
	default:
		fmt.Printf("  Unknown terminal %q, defaulting to %s\n", terminalChoice, defaultTerminal)
		terminalChoice = defaultTerminal
	}

	// New tmux sessions: what zen opens in them (config.TmuxConfig).
	var tmuxCfg config.TmuxConfig
	if terminalChoice == "tmux" {
		fmt.Println()
		fmt.Println("Each new tmux session can start with a command in its first window, and")
		fmt.Println("an Agents window. You can change these later in the tmux section of config.yaml.")
		// The default stays unset, so zen can type its full path when it
		// isn't on PATH (see TmuxConfig.FirstWindow).
		first, err := prompt(scanner, "Command for the first window (none for nothing)", "zen inbox")
		if err != nil {
			return err
		}
		switch first = strings.TrimSpace(first); {
		case strings.EqualFold(first, "none"):
			tmuxCfg.FirstWindowCommand = new(string)
		case first != "zen inbox":
			tmuxCfg.FirstWindowCommand = &first
		}
		tmuxCfg.AgentsWindow = askYesNo(scanner, "Also open an Agents window in each new session?", false)
		if tmuxCfg.AgentsWindow {
			defaultCmd := agent.New(agent.Kind(agentChoice), "").AgentsCommand()
			// Only a changed command is written, so the default keeps
			// following the agent if you switch agents later.
			cmd, err := prompt(scanner, "  Command for the Agents window", defaultCmd)
			if err != nil {
				return err
			}
			if cmd != defaultCmd {
				tmuxCfg.AgentsWindowCommand = cmd
			}
			dir, err := prompt(scanner, "  Directory for the Agents window", config.DefaultAgentsWindowDir)
			if err != nil {
				return err
			}
			if dir = strings.TrimSpace(dir); dir != config.DefaultAgentsWindowDir {
				tmuxCfg.AgentsWindowDir = dir
			}
		}
	}
	fmt.Println()

	authorList := strings.Split(authors, ",")
	for i, a := range authorList {
		authorList[i] = strings.TrimSpace(a)
	}

	cfg := newSetupConfig(repoMap, authorList, agentChoice, terminalChoice)
	cfg.Tmux = tmuxCfg
	data, err := marshalConfig(&cfg)
	if err != nil {
		return err
	}
	// Answers are checked as they are given; this applies the same final check
	// as an unattended install so the two can never write different things.
	if err := validateSetupConfig(data); err != nil {
		return err
	}
	// The user already confirmed overwriting an existing config above.
	if _, err := writeConfig(configPath, data, true, nil); err != nil {
		return err
	}

	fmt.Println(ui.GreenText("✓ Config written to " + configPath))
	fmt.Println()

	// Install slash-command prompts for the chosen agent
	installedCount := 0
	if !opts.skipPrompts {
		ag := agent.New(agent.Kind(agentChoice), "")
		if installedCount, err = installAgentPrompts(scanner, ag); err != nil {
			return err
		}
	}

	if terminalChoice == "tmux" {
		// config.yaml is written by now: a tmux config zen can't edit, such
		// as one a dotfiles manager keeps read-only, is no reason to fail.
		if err := setupTmux(scanner); err != nil {
			ui.LogWarn(err.Error())
			fmt.Println()
		}
	}

	fmt.Println("Next steps:")
	fmt.Println("  zen status          — see dashboard")
	fmt.Println("  zen watch start     — start background daemon")
	fmt.Println("  zen inbox           — check pending PR reviews")
	if installedCount > 0 {
		if agentChoice == "codex" {
			// Codex expands custom prompts only inside its TUI composer.
			fmt.Println("  codex, then type /review-pr — review a PR")
		} else {
			fmt.Println("  claude /review-pr   — review a PR")
		}
	}
	fmt.Println()

	return nil
}

// readLine reads one trimmed line, failing with errStdinClosed at end of input
// instead of returning "" forever.
func readLine(scanner *bufio.Scanner) (string, error) {
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", fmt.Errorf("reading stdin: %w", err)
		}
		fmt.Println()
		return "", errStdinClosed
	}
	return strings.TrimSpace(scanner.Text()), nil
}

// prompt asks for input with a default value shown in brackets.
func prompt(scanner *bufio.Scanner, label, defaultVal string) (string, error) {
	fmt.Printf("%s [%s]: ", label, defaultVal)
	val, err := readLine(scanner)
	if err != nil {
		return "", err
	}
	if val == "" {
		return defaultVal, nil
	}
	return val, nil
}

// promptRequired asks for input and repeats until a non-empty value is given.
func promptRequired(scanner *bufio.Scanner, label string) (string, error) {
	return promptValid(scanner, label, "", nil)
}

// promptValid asks for input until validate accepts it, printing why it did
// not. An empty answer takes defaultVal; with no default, an answer is
// required. A nil validate accepts any non-empty answer.
func promptValid(scanner *bufio.Scanner, label, defaultVal string, validate func(string) error) (string, error) {
	for {
		if defaultVal != "" {
			fmt.Printf("%s [%s]: ", label, defaultVal)
		} else {
			fmt.Printf("%s: ", label)
		}
		val, err := readLine(scanner)
		if err != nil {
			return "", err
		}
		if val == "" {
			val = defaultVal
		}
		if val == "" {
			fmt.Println("  (required)")
			continue
		}
		if validate != nil {
			if err := validate(val); err != nil {
				fmt.Printf("  %v\n", err)
				continue
			}
		}
		return val, nil
	}
}

// embeddedPromptNames lists the slash-command prompts built into zen, named
// without extension.
func embeddedPromptNames() []string {
	entries, err := fs.ReadDir(EmbeddedCommands, "commands")
	if err != nil {
		// No embedded prompts (shouldn't happen with a proper build)
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
		}
	}
	return names
}

// installPrompts installs every embedded slash-command prompt that the agent
// does not already have, and returns how many it wrote.
func installPrompts(ag agent.Agent) (int, error) {
	entries, err := fs.ReadDir(EmbeddedCommands, "commands")
	if err != nil {
		return 0, nil
	}
	installed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		srcData, err := fs.ReadFile(EmbeddedCommands, "commands/"+e.Name())
		if err != nil {
			return installed, fmt.Errorf("reading embedded %s: %w", e.Name(), err)
		}
		name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		wrote, err := ag.EnsurePrompt(name, srcData)
		if err != nil {
			return installed, err
		}
		if wrote {
			installed++
		}
	}
	return installed, nil
}

// installAgentPrompts asks the user, then installs the embedded slash-command
// prompts into the chosen agent's prompts directory.
func installAgentPrompts(scanner *bufio.Scanner, ag agent.Agent) (int, error) {
	names := embeddedPromptNames()
	if len(names) == 0 {
		return 0, nil
	}

	targetDir := ag.PromptsDir()
	fmt.Printf("Install %s slash-command prompts?\n", ag.Kind())
	fmt.Printf("  Prompts: %s\n", strings.Join(names, ", "))
	fmt.Printf("  Target:  %s\n", targetDir)
	fmt.Print("Install? [Y/n]: ")
	answer, err := readLine(scanner)
	if err != nil {
		return 0, err
	}
	answer = strings.ToLower(answer)
	if answer == "n" || answer == "no" {
		fmt.Println()
		return 0, nil
	}

	installed, err := installPrompts(ag)
	if err != nil {
		return installed, err
	}
	fmt.Println(ui.GreenText(fmt.Sprintf("✓ Installed %d prompt(s) to %s", installed, targetDir)))
	fmt.Println()
	return installed, nil
}

// setupTmux adds zen's block to the tmux config and reloads it. With a
// scanner it asks first; without one (zen setup tmux) it just does it.
func setupTmux(scanner *bufio.Scanner) error {
	if !tmux.Installed() {
		ui.LogWarn("tmux is not installed: skipping its settings. Run `zen setup tmux` once it is.")
		return nil
	}
	path := tmux.ConfPath(homeDir())
	short := ui.ShortenHome(path, homeDir())
	zenConf := filepath.Join(config.Dir(), "tmux.conf")
	shortZen := ui.ShortenHome(zenConf, homeDir())
	if scanner != nil && !askYesNo(scanner, fmt.Sprintf(
		"Write zen's tmux settings to %s and read them from %s (window markers, focus tracking, prefix + W, new-session setup)?",
		shortZen, short), true) {
		fmt.Println("  Skipped. Run `zen setup tmux` to add them later.")
		fmt.Println()
		return nil
	}

	zenBin, err := zenbin.Path()
	if err != nil {
		return fmt.Errorf("finding the zen executable: %w", err)
	}
	changed, err := tmux.InstallConf(path, zenConf, zenBin)
	if userErr := (*tmux.UserConfError)(nil); errors.As(err, &userErr) {
		// zen's own settings are written and up to date: reading them is
		// one block in the user's config, the one zen would have written,
		// so a later zen setup tmux recognises it.
		block, _ := tmux.ConfBlock(zenConf)
		return fmt.Errorf("%w. Add these lines to it yourself:\n%s", err, strings.TrimRight(block, "\n"))
	}
	if errors.Is(err, tmux.ErrUnquotable) {
		return fmt.Errorf("%w (zen's executable, or ZEN_HOME)", err)
	}
	if err != nil {
		return fmt.Errorf("writing zen's tmux settings to %s: %w (run `zen setup tmux` once it's fixed)", shortZen, err)
	}
	if changed {
		ui.LogSuccess(fmt.Sprintf("Wrote zen's settings to %s, read from %s", shortZen, short))
	} else {
		ui.LogSuccess(short + " already reads zen's settings")
	}
	if reloaded, err := tmux.Reload(path); err != nil {
		ui.LogWarn(fmt.Sprintf("reloading tmux: %v (run: tmux source-file %s)", err, short))
	} else if reloaded {
		ui.LogSuccess("Reloaded tmux")
	} else {
		fmt.Printf("  tmux reads them when it next starts, or now with: tmux source-file %s\n", short)
	}

	// zen's notifications replace Claude's own in tmux windows, so they are
	// off until this turns them on: a terminal that can't show them would
	// lose Claude's too.
	configPath := filepath.Join(config.Dir(), "config.yaml")
	if on, err := config.EnableTerminalNotify(configPath); err != nil {
		ui.LogWarn(fmt.Sprintf("turning on notify.terminal in %s: %v", configPath, err))
	} else if on {
		ui.LogSuccess("Turned on notify.terminal in " + ui.ShortenHome(configPath, homeDir()))
		fmt.Println("  zen now sends Claude's notifications from tmux windows, in place of Claude's own.")
		fmt.Println("  Your terminal has to show them (see below); set notify.terminal: false to go back.")
	} else if c, err := config.Load(); err == nil && !c.Notify.TerminalEnabled() {
		fmt.Println("  notify.terminal is false in config.yaml: left as it is, so Claude keeps its own notifications.")
	}

	fmt.Println("  Note: prefix + W now picks a window waiting on you, replacing any W binding you had.")
	fmt.Println("  To keep yours, bind it again below zen's line in your tmux config.")

	// What new sessions get. zen setup has just written the config; for zen
	// setup tmux, it is whatever config.yaml says.
	if c, err := config.Load(); err == nil {
		first := c.Tmux.FirstWindow("zen")
		if first == "" {
			first = "(nothing)"
		}
		agents := "(off)"
		if cmd := c.Tmux.AgentsWindowCmd(c.NewAgent("")); cmd != "" {
			agents = fmt.Sprintf("%s, in %s", cmd, ui.ShortenHome(c.Tmux.GetAgentsWindowDir(), homeDir()))
		}
		fmt.Println()
		fmt.Println("Each new tmux session gets:")
		fmt.Printf("  First window:   %s\n", first)
		fmt.Printf("  Agents window:  %s\n", agents)
		fmt.Println("  Change them in the tmux section of ~/.zen/config.yaml; they apply to")
		fmt.Println("  sessions created after that. Sessions that already exist are left alone.")
		if unknown := c.Notify.UnknownTerminalEvents(); len(unknown) > 0 {
			fmt.Println()
			ui.LogWarn(fmt.Sprintf("notify.terminal_events has values zen doesn't know: %s. Known: %s",
				strings.Join(unknown, ", "), strings.Join(config.TerminalEvents, ", ")))
		}
	}

	fmt.Println()
	fmt.Println("For notifications on the computer you ssh from:")
	fmt.Println("  Ghostty  shows them as is.")
	fmt.Println("  iTerm2   Settings → Profiles → Terminal: turn on Notification Center Alerts,")
	fmt.Println("           then Filter Alerts → Send escape sequence-generated alerts.")
	fmt.Println("  Either   needs notification permission in macOS System Settings.")
	fmt.Println()
	return nil
}

// askYesNo asks a yes/no question, where an empty answer means def.
func askYesNo(scanner *bufio.Scanner, question string, def bool) bool {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	fmt.Printf("%s %s: ", question, hint)
	scanner.Scan()
	switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
	case "y", "yes":
		return true
	case "n", "no":
		return false
	}
	return def
}
