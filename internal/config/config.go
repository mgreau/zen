package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/notify"
	"github.com/mgreau/zen/internal/tmux"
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
	WorktreeLayout string       `yaml:"worktree_layout"`
	Notify         NotifyConfig `yaml:"notify,omitempty"`
	Tmux           TmuxConfig   `yaml:"tmux,omitempty"`
}

// TmuxConfig sets up each new tmux session, through the hook `zen setup
// tmux` installs. It takes effect for sessions created after a change, with
// no need to run setup again.
type TmuxConfig struct {
	// FirstWindowCommand is typed into the first window of each new
	// session, such as "zen inbox" or "zen dashboard". Unset or empty means
	// nothing: it is opt-in, since it types into your terminal.
	FirstWindowCommand string `yaml:"first_window_command,omitempty"`
	// AgentsWindow also opens an "Agents" window in the background.
	AgentsWindow bool `yaml:"agents_window,omitempty"`
	// AgentsWindowCommand runs in the Agents window, such as "claude".
	// Empty means the agent's view of its sessions: "claude agents", or
	// "codex agents".
	AgentsWindowCommand string `yaml:"agents_window_command,omitempty"`
	// AgentsWindowDir is the Agents window's working directory. Empty means
	// ~/git, so the agent doesn't ask to trust your home directory each time.
	AgentsWindowDir string `yaml:"agents_window_dir,omitempty"`
}

// DefaultAgentsWindowDir is the Agents window's directory unless
// tmux.agents_window_dir says otherwise.
const DefaultAgentsWindowDir = "~/git"

// FirstWindow returns the command typed into each new session's first
// window, or "" for none. A command that starts with "zen " is run as zen
// is run from a shell, given as zen, since zen may not be on PATH.
func (t TmuxConfig) FirstWindow(zen string) string {
	cmd := strings.TrimSpace(t.FirstWindowCommand)
	if rest, ok := strings.CutPrefix(cmd, "zen "); ok {
		return zen + " " + rest
	}
	return cmd
}

// AgentsWindowCmd returns the command for the Agents window, or "" when it
// is off. ag is the configured agent, for the default.
func (t TmuxConfig) AgentsWindowCmd(ag agent.Agent) string {
	if !t.AgentsWindow {
		return ""
	}
	if cmd := strings.TrimSpace(t.AgentsWindowCommand); cmd != "" {
		return cmd
	}
	return ag.AgentsCommand()
}

// GetAgentsWindowDir returns the Agents window's directory, with a leading
// "~/" expanded.
func (t TmuxConfig) GetAgentsWindowDir() string {
	dir := t.AgentsWindowDir
	if dir == "" {
		dir = DefaultAgentsWindowDir
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(os.Getenv("HOME"), dir[1:])
	}
	return dir
}

// NotifyConfig holds what the daemon does for a notification besides showing
// it on the desktop (see notify.Configure).
type NotifyConfig struct {
	// Command is a shell command run for each notification, such as a curl
	// to a push service. Empty means none.
	Command string `yaml:"command,omitempty"`
	// Events limits Command to these events (see notify.Events). Empty
	// means all of them.
	Events []string `yaml:"events,omitempty"`

	// Terminal turns zen's own notifications for Claude in tmux windows on
	// or off; unset means off, and `zen setup tmux` turns it on, since a
	// terminal that can't show them would otherwise lose Claude's own
	// notifications too. They replace Claude's built-in ones there,
	// naming the worktree or PR and quoting Claude, and reach the computer
	// you ssh from through tmux. See TerminalEnabled.
	Terminal *bool `yaml:"terminal,omitempty"`
	// TerminalEvents are the Claude events zen notifies about: "stop" (a
	// turn ended) and Claude's notification types, such as
	// "permission_prompt". Unset means DefaultTerminalEvents; an empty list
	// means none.
	TerminalEvents []string `yaml:"terminal_events,omitempty"`
	// TerminalSequence is the escape sequence for the notification: "auto"
	// (the default), "osc777" (Ghostty) or "osc9" (iTerm2 and others).
	TerminalSequence string `yaml:"terminal_sequence,omitempty"`
}

// DefaultTerminalEvents are the Claude events zen notifies about unless
// notify.terminal_events says otherwise. Claude's "idle_prompt" is left out:
// it repeats "stop", a minute later.
var DefaultTerminalEvents = []string{"stop", "stop_failure", "permission_prompt", "elicitation_dialog"}

// TerminalEvents lists the values notify.terminal_events takes: zen's
// names for the end of a turn, and Claude Code's notification types.
var TerminalEvents = []string{
	"stop", "stop_failure",
	"permission_prompt", "idle_prompt", "elicitation_dialog", "elicitation_url_dialog",
	"elicitation_complete", "elicitation_response", "auth_success", "auth_storage_failure",
	"agent_needs_input", "agent_completed", "plugin_notification",
	"quota_auto_resume_fired", "quota_auto_resume_stale", "quota_auto_resume_disabled",
}

// TerminalEnabled reports whether zen sends its own notifications for
// Claude in tmux windows.
func (n NotifyConfig) TerminalEnabled() bool {
	return n.Terminal != nil && *n.Terminal
}

// EnableTerminalNotify sets notify.terminal to true in the config file at
// path, keeping the rest of the file, comments included. It leaves a value
// the file already sets, true or false, as it is, and reports whether it
// changed the file. A missing file is not an error: there is nothing to turn on.
func EnableTerminalNotify(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return false, fmt.Errorf("%s is not a YAML mapping", path)
	}
	root := doc.Content[0]
	mapping := func(m *yaml.Node, key string) *yaml.Node {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == key {
				return m.Content[i+1]
			}
		}
		return nil
	}
	notify := mapping(root, "notify")
	if notify == nil || (notify.Kind == yaml.ScalarNode && notify.Tag == "!!null") {
		notify = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "notify"}, notify)
	}
	if notify.Kind != yaml.MappingNode {
		return false, fmt.Errorf("notify in %s is not a mapping", path)
	}
	if mapping(notify, "terminal") != nil {
		return false, nil
	}
	notify.Content = append(notify.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "terminal"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return false, err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return true, os.WriteFile(path, out, mode)
}

// UnknownTerminalEvents returns the notify.terminal_events values zen doesn't
// know. They are kept, since Claude may have added a notification type since
// this list was written, but a misspelt one quietly drops its notifications
// (with Claude's own turned off in zen's windows), so zen warns about them.
func (n NotifyConfig) UnknownTerminalEvents() []string {
	var unknown []string
	for _, e := range n.TerminalEvents {
		if !slices.Contains(TerminalEvents, e) {
			unknown = append(unknown, e)
		}
	}
	return unknown
}

// GetTerminalEvents returns the Claude events zen notifies about.
func (n NotifyConfig) GetTerminalEvents() []string {
	if n.TerminalEvents == nil {
		return DefaultTerminalEvents
	}
	return n.TerminalEvents
}

// GetTerminalSequence returns the notification escape sequence.
func (n NotifyConfig) GetTerminalSequence() tmux.Sequence {
	if n.TerminalSequence == "" {
		return tmux.SequenceAuto
	}
	return tmux.Sequence(n.TerminalSequence)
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

func zenHome() string {
	return Dir()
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
	return filepath.Join(zenHome(), "config.yaml")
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
	for _, e := range cfg.Notify.Events {
		if !slices.Contains(notify.Events(), e) {
			return nil, fmt.Errorf("invalid notify event %q: must be one of %s", e, strings.Join(notify.Events(), ", "))
		}
	}
	if seq := cfg.Notify.GetTerminalSequence(); !slices.Contains(tmux.Sequences(), seq) {
		return nil, fmt.Errorf("invalid notify.terminal_sequence %q: must be auto, osc777, or osc9", seq)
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
	if len(e.Notify.Events) == 0 {
		e.Notify.Events = nil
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
	return filepath.Join(zenHome(), "state")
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
