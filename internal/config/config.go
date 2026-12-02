package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/filelock"
	"gopkg.in/yaml.v3"
)

// Config holds the complete zen configuration.
type Config struct {
	Repos        map[string]RepoConfig `yaml:"repos"`
	WatchPaths   []string              `yaml:"watch_paths"`
	Authors      []string              `yaml:"authors"`
	PollInterval string                `yaml:"poll_interval"`
	Agent        string                `yaml:"agent"` // "claude" (default) or "codex"
	ClaudeBin    string                `yaml:"claude_bin"`
	CodexBin     string                `yaml:"codex_bin"`
	Stack        string                `yaml:"stack"`        // agent-stack launcher for all sessions
	ReviewStack  string                `yaml:"review_stack"` // agent-stack launcher for PR reviews, ahead of stack
	Terminal     string                `yaml:"terminal"`     // "iterm", "ghostty", "kitty", "macos", or "agent-deck"
	BranchPrefix string                `yaml:"branch_prefix"`
	IgnoreDrafts bool                  `yaml:"ignore_drafts"`
	// KeepSessionsOnDelete keeps agent session history when `zen work delete`
	// removes a worktree.
	KeepSessionsOnDelete bool        `yaml:"keep_sessions_on_delete"`
	Watch                WatchConfig `yaml:"watch"`
	Slack                SlackConfig `yaml:"slack"`

	// WorktreeLayout is where new worktrees are created: "sibling"
	// (default) beside the clone, or "nested" inside it under _worktrees/.
	// Per-repo overrides live on RepoConfig.
	WorktreeLayout string `yaml:"worktree_layout"`
}

// Worktree layout values for worktree_layout.
const (
	// LayoutSibling places worktrees beside the clone, at
	// <base_path>/<name>. The default, and the only layout before the key
	// existed.
	LayoutSibling = "sibling"
	// LayoutNested places worktrees inside the clone, at
	// <base_path>/<repo>/_worktrees/<name>, kept out of git status through
	// the clone's info/exclude.
	LayoutNested = "nested"
)

// SlackConfig holds configuration for the Slack task watcher: polling for the
// user's own emoji reaction on a message, then spinning up a feature worktree
// seeded with the thread as context. Disabled unless Enabled is explicitly
// set to true. The Slack token itself is never stored here — it's read from
// the ZEN_SLACK_TOKEN environment variable at daemon startup.
type SlackConfig struct {
	Enabled      bool   `yaml:"enabled"`
	Emoji        string `yaml:"emoji"`         // reaction name (no colons) that flags a task, default "claudecode"
	DefaultRepo  string `yaml:"default_repo"`  // short repo name (from repos:) worktrees are created in
	PollInterval string `yaml:"poll_interval"` // default "5m"
	AckReaction  string `yaml:"ack_reaction"`  // reaction added on pickup, default "eyes"
	DoneEmoji    string `yaml:"done_emoji"`    // reaction (on the original message) or a merged PR from the worktree's branch stops further completion DMs, default "done_check"
}

// GetEmoji returns the configured reaction name, defaulting to "claudecode".
func (s SlackConfig) GetEmoji() string {
	if s.Emoji != "" {
		return s.Emoji
	}
	return "claudecode"
}

// GetAckReaction returns the reaction added on pickup, defaulting to "eyes".
func (s SlackConfig) GetAckReaction() string {
	if s.AckReaction != "" {
		return s.AckReaction
	}
	return "eyes"
}

// GetDoneEmoji returns the reaction name that marks a task done, defaulting
// to "done_check".
func (s SlackConfig) GetDoneEmoji() string {
	if s.DoneEmoji != "" {
		return s.DoneEmoji
	}
	return "done_check"
}

// PollIntervalDuration returns the Slack poll interval, defaulting to 5 minutes.
func (s SlackConfig) PollIntervalDuration() time.Duration {
	if s.PollInterval != "" {
		if d, err := time.ParseDuration(s.PollInterval); err == nil {
			return d
		}
	}
	return 5 * time.Minute
}

// WatchConfig holds configuration for the watch daemon's workqueue behavior.
type WatchConfig struct {
	DispatchInterval    string `yaml:"dispatch_interval"`     // default "10s"
	CleanupInterval     string `yaml:"cleanup_interval"`      // default "1h"
	SessionScanInterval string `yaml:"session_scan_interval"` // default "10s"
	CleanupAfterMerge   string `yaml:"cleanup_after_merge"`   // default "1h"
	Concurrency         int    `yaml:"concurrency"`           // default 2
	MaxRetries          int    `yaml:"max_retries"`           // default 5
	DigestInterval      string `yaml:"digest_interval"`       // "" = disabled, e.g. "2h"

	// Deprecated: merged-review cleanup is gated by CleanupAfterMerge. Still
	// parsed so existing config files load; the daemon no longer reads it.
	CleanupAfterDays int `yaml:"cleanup_after_days,omitempty"`
}

// DispatchIntervalDuration returns the dispatch interval as a time.Duration,
// falling back to the default of 10 seconds.
func (w WatchConfig) DispatchIntervalDuration() time.Duration {
	if w.DispatchInterval != "" {
		if d, err := time.ParseDuration(w.DispatchInterval); err == nil {
			return d
		}
	}
	return 10 * time.Second
}

// CleanupIntervalDuration returns the cleanup interval as a time.Duration,
// falling back to the default of 1 hour.
func (w WatchConfig) CleanupIntervalDuration() time.Duration {
	if w.CleanupInterval != "" {
		if d, err := time.ParseDuration(w.CleanupInterval); err == nil {
			return d
		}
	}
	return 1 * time.Hour
}

// CleanupAfterMergeDuration returns how long after a PR merges (GitHub's
// mergedAt) the daemon waits before removing its review worktree, defaulting
// to 1 hour. Zero removes it on the next cleanup scan. An unparsable or
// negative value falls back to the default.
func (w WatchConfig) CleanupAfterMergeDuration() time.Duration {
	if w.CleanupAfterMerge != "" {
		if d, err := time.ParseDuration(w.CleanupAfterMerge); err == nil && d >= 0 {
			return d
		}
	}
	return 1 * time.Hour
}

// GetCleanupAfterDays returns CleanupAfterDays with a default of 5.
//
// Deprecated: merged-review cleanup uses CleanupAfterMergeDuration.
func (w WatchConfig) GetCleanupAfterDays() int {
	if w.CleanupAfterDays > 0 {
		return w.CleanupAfterDays
	}
	return 5
}

// GetConcurrency returns the concurrency limit with a default of 2.
func (w WatchConfig) GetConcurrency() int {
	if w.Concurrency > 0 {
		return w.Concurrency
	}
	return 2
}

// GetMaxRetries returns the max retries with a default of 5.
func (w WatchConfig) GetMaxRetries() int {
	if w.MaxRetries > 0 {
		return w.MaxRetries
	}
	return 5
}

// DigestIntervalDuration returns the digest interval duration and whether it is enabled.
// An empty DigestInterval string disables the digest (returns 0, false).
func (w WatchConfig) DigestIntervalDuration() (time.Duration, bool) {
	if w.DigestInterval == "" {
		return 0, false
	}
	d, err := time.ParseDuration(w.DigestInterval)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

// SessionScanIntervalDuration returns the session scan interval as a time.Duration,
// falling back to the default of 10 seconds.
func (w WatchConfig) SessionScanIntervalDuration() time.Duration {
	if w.SessionScanInterval != "" {
		if d, err := time.ParseDuration(w.SessionScanInterval); err == nil {
			return d
		}
	}
	return 10 * time.Second
}

// RepoConfig holds per-repository configuration.
type RepoConfig struct {
	FullName    string `yaml:"full_name"`
	BasePath    string `yaml:"base_path"`
	Stack       string `yaml:"stack"`        // overrides the top-level stack for this repo
	ReviewStack string `yaml:"review_stack"` // overrides stack for PR reviews in this repo
	// WorktreeLayout overrides the global worktree_layout for this repo.
	// Empty means inherit. Useful where nesting is wrong for reasons zen
	// cannot see -- a Docker build context (which honours .dockerignore,
	// not .gitignore, and would copy every worktree into the image), or a
	// repo whose tooling walks the tree without consulting git.
	WorktreeLayout string `yaml:"worktree_layout"`
}

// Dir is the zen config and state directory. ZEN_HOME overrides the default
// ~/.zen so a test harness (or a second install) does not share last_check.json
// or config.yaml with a day-to-day daemon.
func Dir() string {
	if d := strings.TrimSpace(os.Getenv("ZEN_HOME")); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".zen")
}

// Load reads the YAML config from ~/.zen/config.yaml.
// Returns an error if the config file does not exist or is invalid.
func Load() (*Config, error) {
	yamlPath := Path()
	data, err := os.ReadFile(yamlPath)
	if err != nil {
		return nil, fmt.Errorf("config file not found: %s\nRun 'zen setup' to create it", yamlPath)
	}

	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", yamlPath, err)
	}
	return cfg, nil
}

// Path is the config file zen reads: config.yaml under Dir.
func Path() string {
	return filepath.Join(Dir(), "config.yaml")
}

// Parse decodes config YAML, applies defaults for optional fields, validates
// the agent and terminal, and expands ~ in base paths. Load uses it for the
// config file; zen setup uses it to check a config before writing one.
func Parse(data []byte) (*Config, error) {
	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	return finish(cfg)
}

// ParseStrict is Parse, except that a key zen does not know (a typo such as
// "authers") is an error instead of being ignored. zen setup uses it for a
// config it installs; Load stays lenient so the daemon's live reload keeps
// working while a config is being edited.
func ParseStrict(data []byte) (*Config, error) {
	cfg := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(cfg)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if err == nil {
		// Load reads only the first document, so a second one would be
		// installed without ever being checked or used.
		var extra yaml.Node
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("config holds more than one YAML document (---); zen reads only the first")
		}
	}
	return finish(cfg)
}

// finish applies defaults, validates the agent and terminal, and expands
// paths on a decoded config.
func finish(cfg *Config) (*Config, error) {
	// Apply defaults for optional fields
	if cfg.PollInterval == "" {
		cfg.PollInterval = "5m"
	}
	if cfg.ClaudeBin == "" {
		cfg.ClaudeBin = "claude"
	}
	if cfg.CodexBin == "" {
		cfg.CodexBin = "codex"
	}
	if cfg.Agent == "" {
		cfg.Agent = "claude" // default for backward compatibility
	}
	if cfg.Agent != "claude" && cfg.Agent != "codex" {
		return nil, fmt.Errorf("invalid agent %q: must be \"claude\" or \"codex\"", cfg.Agent)
	}
	if cfg.Terminal == "" {
		cfg.Terminal = defaultTerminal()
	}
	switch cfg.Terminal {
	case "iterm", "ghostty", "kitty", "macos", "tmux", "agent-deck":
	default:
		return nil, fmt.Errorf("invalid terminal type %q: must be \"iterm\", \"ghostty\", \"kitty\", \"macos\", \"tmux\", or \"agent-deck\"", cfg.Terminal)
	}
	if cfg.Repos == nil {
		cfg.Repos = make(map[string]RepoConfig)
	}
	if cfg.WorktreeLayout == "" {
		cfg.WorktreeLayout = LayoutSibling
	}
	if err := validLayout(cfg.WorktreeLayout); err != nil {
		return nil, err
	}
	for name, repo := range cfg.Repos {
		if repo.WorktreeLayout == "" {
			continue
		}
		if err := validLayout(repo.WorktreeLayout); err != nil {
			return nil, fmt.Errorf("repo %q: %w", name, err)
		}
	}

	cfg.expandPaths()
	return cfg, nil
}

// Equivalent reports whether c and o configure zen the same way once every
// default is applied: an unset field and one set to its default compare
// equal, as do "1h" and "60m". zen setup uses it to decide that re-running
// the same install changes nothing, even after an upgrade adds config keys or
// when the file was written by a version that spelled defaults out. Both
// configs must come from Parse or ParseStrict.
func (c *Config) Equivalent(o *Config) bool {
	return reflect.DeepEqual(c.effective(), o.effective())
}

// effective is a copy of c with each default resolved the way the daemon and
// commands resolve it, so two configs can be compared by value.
func (c *Config) effective() Config {
	e := *c
	e.PollInterval = normalizeDuration(e.PollInterval)
	if e.WorktreeLayout == "" {
		e.WorktreeLayout = LayoutSibling
	}
	if c.Repos != nil {
		e.Repos = make(map[string]RepoConfig, len(c.Repos))
		for name, r := range c.Repos {
			r.WorktreeLayout = c.WorktreeLayoutFor(name)
			e.Repos[name] = r
		}
	}
	if len(e.WatchPaths) == 0 {
		e.WatchPaths = nil
	}
	if len(e.Authors) == 0 {
		e.Authors = nil
	}

	w := c.Watch
	digest := ""
	if d, ok := w.DigestIntervalDuration(); ok {
		digest = d.String()
	}
	e.Watch = WatchConfig{
		DispatchInterval:    w.DispatchIntervalDuration().String(),
		CleanupInterval:     w.CleanupIntervalDuration().String(),
		SessionScanInterval: w.SessionScanIntervalDuration().String(),
		CleanupAfterMerge:   w.CleanupAfterMergeDuration().String(),
		Concurrency:         w.GetConcurrency(),
		MaxRetries:          w.GetMaxRetries(),
		DigestInterval:      digest,
		// CleanupAfterDays is deprecated and read by nothing.
	}

	sl := c.Slack
	e.Slack = SlackConfig{
		Enabled:      sl.Enabled,
		Emoji:        sl.GetEmoji(),
		DefaultRepo:  sl.DefaultRepo,
		PollInterval: sl.PollIntervalDuration().String(),
		AckReaction:  sl.GetAckReaction(),
		DoneEmoji:    sl.GetDoneEmoji(),
	}
	return e
}

// normalizeDuration rewrites a parsable duration in canonical form ("60m" and
// "1h" both become "1h0m0s") and leaves anything else as it is.
func normalizeDuration(s string) string {
	if d, err := time.ParseDuration(s); err == nil {
		return d.String()
	}
	return s
}

// repoShortName is what a repo's short name may look like. It names worktree
// directories (<short>-pr-N), so it cannot hold a path separator or space or
// start like a flag.
var repoShortName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidateRepos reports a config zen cannot work with: no repos, a short name
// that cannot name a worktree directory, or a repo without an owner/name
// full_name or a base_path. Load does not enforce this
// (a hand-edited config may be mid-change and the daemon reloads it live);
// zen setup does, so a provisioned machine starts with a usable config.
func (c *Config) ValidateRepos() error {
	if len(c.Repos) == 0 {
		return fmt.Errorf("no repos configured")
	}
	for _, name := range c.sortedRepoNames() {
		if err := ValidateRepoShortName(name); err != nil {
			return err
		}
		repo := c.Repos[name]
		if err := ValidateRepoFullName(repo.FullName); err != nil {
			return fmt.Errorf("repo %q: %w", name, err)
		}
		if strings.TrimSpace(repo.BasePath) == "" {
			return fmt.Errorf("repo %q: base_path is required", name)
		}
	}
	return nil
}

// ValidateRepoShortName reports a repo short name that cannot name a worktree
// directory.
func ValidateRepoShortName(name string) error {
	if !repoShortName.MatchString(name) {
		return fmt.Errorf("repo short name %q must be letters, digits, '.', '_' or '-', starting with a letter or digit", name)
	}
	return nil
}

// ValidateRepoFullName reports a full_name that is not owner/name.
func ValidateRepoFullName(full string) error {
	owner, rest, ok := strings.Cut(full, "/")
	if !ok || owner == "" || rest == "" || strings.Contains(rest, "/") {
		return fmt.Errorf("full_name %q must be owner/name", full)
	}
	return nil
}

func (c *Config) sortedRepoNames() []string {
	names := c.RepoNames()
	sort.Strings(names)
	return names
}

// validLayout rejects an unrecognised worktree_layout. Failing at load is
// deliberate: a typo that silently fell back to the default would scatter
// worktrees in the layout the user was trying to move away from.
func validLayout(layout string) error {
	switch layout {
	case LayoutSibling, LayoutNested:
		return nil
	}
	return fmt.Errorf("invalid worktree_layout %q: must be %q or %q", layout, LayoutSibling, LayoutNested)
}

// WorktreeLayoutFor returns the effective layout for a repo: its own
// override when set, otherwise the global default, otherwise sibling.
func (c *Config) WorktreeLayoutFor(short string) string {
	if repo, ok := c.Repos[short]; ok && repo.WorktreeLayout != "" {
		return repo.WorktreeLayout
	}
	if c.WorktreeLayout != "" {
		return c.WorktreeLayout
	}
	return LayoutSibling
}

// GetTerminal returns the configured terminal type.
func (c *Config) GetTerminal() string {
	return c.Terminal
}

// defaultTerminal is the terminal used when the config names none: tmux when
// zen runs inside a tmux session, such as on a workstation reached over ssh
// with no terminal application to drive, and iTerm otherwise, as before.
func defaultTerminal() string {
	if os.Getenv("TMUX") != "" {
		return "tmux"
	}
	return "iterm"
}

// AgentKind returns the effective agent kind. A non-empty override (e.g. from
// a --agent flag) wins over the configured default.
func (c *Config) AgentKind(override string) string {
	if override != "" {
		return override
	}
	if c.Agent != "" {
		return c.Agent
	}
	return "claude"
}

// NewAgent builds the configured agent, honouring an optional override kind.
func (c *Config) NewAgent(override string) agent.Agent {
	kind := c.AgentKind(override)
	bin := c.ClaudeBin
	if kind == "codex" {
		bin = c.CodexBin
	}
	return agent.New(agent.Kind(kind), bin)
}

// GetBranchPrefix returns the prefix for feature branch names.
// Falls back to git config user.name (with spaces replaced by hyphens), then empty string.
func (c *Config) GetBranchPrefix() string {
	if c.BranchPrefix != "" {
		return c.BranchPrefix
	}
	// Try git config user.name; replace spaces so the prefix is branch-safe.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "config", "user.name").Output()
	if err == nil {
		name := strings.ReplaceAll(strings.TrimSpace(string(out)), " ", "-")
		if name != "" {
			return name
		}
	}
	return ""
}

// expandPaths replaces ~ with $HOME in base paths.
func (c *Config) expandPaths() {
	home := os.Getenv("HOME")
	for name, repo := range c.Repos {
		if strings.HasPrefix(repo.BasePath, "~/") {
			repo.BasePath = filepath.Join(home, repo.BasePath[2:])
			c.Repos[name] = repo
		}
	}
}

// RepoNames returns all configured short repo names.
func (c *Config) RepoNames() []string {
	names := make([]string, 0, len(c.Repos))
	for name := range c.Repos {
		names = append(names, name)
	}
	return names
}

// RepoFullNames lists every configured repository as owner/repo, sorted so a
// poll queries them in a stable order. Repos with no full_name are skipped:
// they cannot be scoped in a GitHub search.
func (c *Config) RepoFullNames() []string {
	full := make([]string, 0, len(c.Repos))
	for _, repo := range c.Repos {
		if repo.FullName == "" {
			continue
		}
		full = append(full, repo.FullName)
	}
	sort.Strings(full)
	return full
}

// RepoFullName maps a short name to full GitHub owner/repo.
func (c *Config) RepoFullName(short string) string {
	if repo, ok := c.Repos[short]; ok {
		return repo.FullName
	}
	return short
}

// RepoShortName maps a full GitHub owner/repo to short name.
func (c *Config) RepoShortName(full string) string {
	for name, repo := range c.Repos {
		if repo.FullName == full {
			return name
		}
	}
	// Fallback: return last path component
	parts := strings.Split(full, "/")
	return parts[len(parts)-1]
}

// ConfiguredRepo returns the config short name for a GitHub owner/repo.
// Unlike RepoShortName, it does not fall back to the last path component, so
// an unconfigured repo is not mistaken for a configured one that happens to
// share a name.
func (c *Config) ConfiguredRepo(full string) (string, bool) {
	for name, repo := range c.Repos {
		if repo.FullName == full {
			return name, true
		}
	}
	return "", false
}

// AddRepo registers short → rc in ~/.zen/config.yaml. It edits the parsed
// YAML document, so comments survive, but the file is re-serialised: blank
// lines are dropped and indentation is normalised to two spaces.
// It reports whether the file was modified: false means an identical entry
// already exists. A short name or full name that is already configured with
// different values is an error rather than a silent overwrite.
//
// A symlinked config (stow, chezmoi, home-manager) is followed and the
// target edited, so the link and the dotfiles copy stay in step. A read-only
// target, such as a file in the Nix store, is refused with the entry to add
// at its source, rather than replaced by a local copy.
//
// The read-modify-write runs under a cross-process lock next to the target,
// so concurrent `zen repo add` runs and first-use prompts cannot lose each
// other's entries.
//
// short and rc.FullName are checked the way zen setup checks them, so an
// entry AddRepo writes is never one setup's strict check rejects. zen repo
// add takes short from the clone's directory name, which can hold a space.
func AddRepo(short string, rc RepoConfig) (bool, error) {
	if err := ValidateRepoShortName(short); err != nil {
		return false, fmt.Errorf("%w; the short name comes from the clone's directory, so rename it", err)
	}
	if err := ValidateRepoFullName(rc.FullName); err != nil {
		return false, err
	}
	yamlPath := Path()
	target, err := filepath.EvalSymlinks(yamlPath)
	if err != nil {
		return false, fmt.Errorf("config file not found: %s\nRun 'zen setup' to create it", yamlPath)
	}
	fi, err := os.Stat(target)
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", target, err)
	}
	rc.BasePath = collapseHome(rc.BasePath)
	if fi.Mode().Perm()&0o200 == 0 {
		return false, readOnlyConfigError(yamlPath, target, short, rc)
	}

	lock, err := filelock.Acquire(filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".zen.lock"))
	if err != nil {
		return false, err
	}
	defer lock.Release()

	data, err := os.ReadFile(target)
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", target, err)
	}

	existing := &Config{}
	if err := yaml.Unmarshal(data, existing); err != nil {
		return false, fmt.Errorf("parsing %s: %w", yamlPath, err)
	}

	if prev, ok := existing.Repos[short]; ok {
		if prev.FullName == rc.FullName && expandHome(prev.BasePath) == expandHome(rc.BasePath) {
			return false, nil
		}
		return false, fmt.Errorf("repo %q is already configured (full_name: %s, base_path: %s) — edit %s to change it",
			short, prev.FullName, prev.BasePath, yamlPath)
	}
	for name, prev := range existing.Repos {
		if prev.FullName == rc.FullName {
			return false, fmt.Errorf("%s is already configured as %q (base_path: %s) — a repo can only be registered once",
				rc.FullName, name, prev.BasePath)
		}
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false, fmt.Errorf("parsing %s: %w", yamlPath, err)
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	repos := findOrCreateMapping(doc.Content[0], "repos")
	repos.Content = append(repos.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: short},
		&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "full_name"},
			{Kind: yaml.ScalarNode, Value: rc.FullName},
			{Kind: yaml.ScalarNode, Value: "base_path"},
			{Kind: yaml.ScalarNode, Value: rc.BasePath},
		}},
	)

	var buf strings.Builder
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return false, fmt.Errorf("marshalling config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return false, fmt.Errorf("marshalling config: %w", err)
	}

	if err := writeFileAtomic(target, []byte(buf.String()), fi.Mode().Perm()); err != nil {
		return false, err
	}
	return true, nil
}

// readOnlyConfigError explains why a read-only config was not edited and
// gives the entry to add where the file is generated from.
func readOnlyConfigError(yamlPath, target, short string, rc RepoConfig) error {
	where := yamlPath + " is read-only"
	if target != yamlPath {
		where = fmt.Sprintf("%s is a symlink to %s, which is read-only", yamlPath, target)
	}
	return fmt.Errorf("%s; zen will not replace it with a copy. Add this under repos: in the file it is generated from:\n\n  %s:\n    full_name: %s\n    base_path: %s",
		where, short, rc.FullName, rc.BasePath)
}

// writeFileAtomic replaces path with data via a uniquely named temp file in
// the same directory and a rename, so a crash never leaves a truncated file
// and two writers never share a temp file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("writing next to %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("writing %s: %w", tmpPath, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("chmod %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("writing %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}

// findOrCreateMapping returns the value node for key in the mapping root,
// creating an empty mapping (or converting a null `key:` entry) as needed.
func findOrCreateMapping(root *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			val := root.Content[i+1]
			if val.Kind != yaml.MappingNode {
				*val = yaml.Node{Kind: yaml.MappingNode}
			}
			return val
		}
	}
	val := &yaml.Node{Kind: yaml.MappingNode}
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, val)
	return val
}

// collapseHome rewrites an absolute path under $HOME to the ~/ form, which
// is how base paths are conventionally written in the config file.
func collapseHome(p string) string {
	home := os.Getenv("HOME")
	if home != "" && strings.HasPrefix(p, home+"/") {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// expandHome is the inverse of collapseHome, for comparing paths that may
// be written in either form.
func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(os.Getenv("HOME"), p[2:])
	}
	return p
}

// RepoBasePath returns the local base path for a repo (the parent dir
// that contains the main clone directory).
func (c *Config) RepoBasePath(short string) string {
	if repo, ok := c.Repos[short]; ok {
		return repo.BasePath
	}
	return ""
}

// AllBasePaths returns all configured repo base paths.
func (c *Config) AllBasePaths() []string {
	paths := make([]string, 0, len(c.Repos))
	for _, repo := range c.Repos {
		paths = append(paths, repo.BasePath)
	}
	return paths
}

// IsAuthor returns true if the given login is in the authors list.
func (c *Config) IsAuthor(login string) bool {
	for _, a := range c.Authors {
		if a == login {
			return true
		}
	}
	return false
}

// StateDir returns the path to the zen state directory.
func StateDir() string {
	return filepath.Join(Dir(), "state")
}

// EnsureDirs creates required zen directories.
func EnsureDirs() error {
	dirs := []string{
		StateDir(),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}
