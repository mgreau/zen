package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mgreau/zen/internal/tmux"
)

func TestRepoFullName(t *testing.T) {
	cfg := &Config{
		Repos: map[string]RepoConfig{
			"mono":           {FullName: "chainguard-dev/mono", BasePath: "/tmp/test"},
			"os":             {FullName: "wolfi-dev/os", BasePath: "/tmp/test"},
			"images-private": {FullName: "chainguard-images/images-private", BasePath: "/tmp/test"},
		},
	}
	tests := []struct {
		short string
		want  string
	}{
		{"mono", "chainguard-dev/mono"},
		{"os", "wolfi-dev/os"},
		{"images-private", "chainguard-images/images-private"},
		{"unknown", "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.short, func(t *testing.T) {
			got := cfg.RepoFullName(tt.short)
			if got != tt.want {
				t.Errorf("RepoFullName(%q) = %q, want %q", tt.short, got, tt.want)
			}
		})
	}
}

func TestRepoShortName(t *testing.T) {
	cfg := &Config{
		Repos: map[string]RepoConfig{
			"mono":           {FullName: "chainguard-dev/mono", BasePath: "/tmp/test"},
			"os":             {FullName: "wolfi-dev/os", BasePath: "/tmp/test"},
			"images-private": {FullName: "chainguard-images/images-private", BasePath: "/tmp/test"},
		},
	}
	tests := []struct {
		full string
		want string
	}{
		{"chainguard-dev/mono", "mono"},
		{"wolfi-dev/os", "os"},
		{"chainguard-images/images-private", "images-private"},
		{"unknown/repo", "repo"},
	}

	for _, tt := range tests {
		t.Run(tt.full, func(t *testing.T) {
			got := cfg.RepoShortName(tt.full)
			if got != tt.want {
				t.Errorf("RepoShortName(%q) = %q, want %q", tt.full, got, tt.want)
			}
		})
	}

	if _, ok := cfg.ConfiguredRepo("unknown/repo"); ok {
		t.Error("ConfiguredRepo should not match unconfigured repos")
	}
	if got, ok := cfg.ConfiguredRepo("chainguard-dev/mono"); !ok || got != "mono" {
		t.Errorf("ConfiguredRepo(chainguard-dev/mono) = %q, %v", got, ok)
	}
}

func TestIsAuthor(t *testing.T) {
	cfg := &Config{
		Authors: []string{"alice", "bob"},
	}

	if !cfg.IsAuthor("alice") {
		t.Error("IsAuthor(alice) should be true")
	}
	if cfg.IsAuthor("nobody") {
		t.Error("IsAuthor(nobody) should be false")
	}
}

func TestRepoNames(t *testing.T) {
	cfg := &Config{
		Repos: map[string]RepoConfig{
			"a": {FullName: "org/a"},
			"b": {FullName: "org/b"},
		},
	}
	names := cfg.RepoNames()
	if len(names) != 2 {
		t.Errorf("RepoNames() returned %d names, want 2", len(names))
	}
}

func TestLoadYAML(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	zenDir := filepath.Join(tmpDir, ".zen")
	os.MkdirAll(zenDir, 0o755)

	yamlContent := `repos:
  test-repo:
    full_name: org/test-repo
    base_path: ~/git/test
watch_paths:
  - src
authors:
  - testuser
poll_interval: 10m
claude_bin: /usr/local/bin/claude
`
	os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(yamlContent), 0o644)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	if _, ok := cfg.Repos["test-repo"]; !ok {
		t.Error("config should contain test-repo")
	}

	if cfg.Repos["test-repo"].FullName != "org/test-repo" {
		t.Errorf("test-repo full_name = %q, want %q", cfg.Repos["test-repo"].FullName, "org/test-repo")
	}

	expectedBase := filepath.Join(tmpDir, "git/test")
	if cfg.Repos["test-repo"].BasePath != expectedBase {
		t.Errorf("test-repo base_path = %q, want %q", cfg.Repos["test-repo"].BasePath, expectedBase)
	}

	if len(cfg.WatchPaths) != 1 || cfg.WatchPaths[0] != "src" {
		t.Errorf("WatchPaths = %v, want [src]", cfg.WatchPaths)
	}

	if len(cfg.Authors) != 1 || cfg.Authors[0] != "testuser" {
		t.Errorf("Authors = %v, want [testuser]", cfg.Authors)
	}

	if cfg.PollInterval != "10m" {
		t.Errorf("PollInterval = %q, want %q", cfg.PollInterval, "10m")
	}

	if cfg.ClaudeBin != "/usr/local/bin/claude" {
		t.Errorf("ClaudeBin = %q, want %q", cfg.ClaudeBin, "/usr/local/bin/claude")
	}
}

func TestLoadDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	zenDir := filepath.Join(tmpDir, ".zen")
	os.MkdirAll(zenDir, 0o755)

	// Minimal config — only repos
	yamlContent := `repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/mono
`
	os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(yamlContent), 0o644)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	if cfg.PollInterval != "5m" {
		t.Errorf("PollInterval default = %q, want %q", cfg.PollInterval, "5m")
	}
	if cfg.ClaudeBin != "claude" {
		t.Errorf("ClaudeBin default = %q, want %q", cfg.ClaudeBin, "claude")
	}
}

func TestLoadTerminal(t *testing.T) {
	const insideTmux = "/tmp/tmux-1000/default,1234,0"
	tests := []struct {
		name     string
		terminal string
		tmuxEnv  string
		want     string
		wantErr  bool
	}{
		{"default is iterm", "", "", "iterm", false},
		{"default inside tmux is tmux", "", insideTmux, "tmux", false},
		{"explicit terminal wins inside tmux", "iterm", insideTmux, "iterm", false},
		{"iterm", "iterm", "", "iterm", false},
		{"ghostty", "ghostty", "", "ghostty", false},
		{"kitty", "kitty", "", "kitty", false},
		{"macos", "macos", "", "macos", false},
		{"tmux", "tmux", "", "tmux", false},
		{"agent-deck", "agent-deck", "", "agent-deck", false},
		{"invalid", "konsole", "", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)
			t.Setenv("TMUX", tt.tmuxEnv)

			zenDir := filepath.Join(tmpDir, ".zen")
			os.MkdirAll(zenDir, 0o755)

			yamlContent := `repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/mono
`
			if tt.terminal != "" {
				yamlContent += "terminal: " + tt.terminal + "\n"
			}
			os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(yamlContent), 0o644)

			cfg, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got := cfg.GetTerminal(); got != tt.want {
				t.Errorf("GetTerminal() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadMissingConfig(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("ZEN_HOME", "")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() should return error when config file is missing")
	}
}

func TestDir_ZEN_HOME(t *testing.T) {
	home := t.TempDir()
	zenHome := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZEN_HOME", zenHome)

	if got := Dir(); got != zenHome {
		t.Fatalf("Dir() = %q, want ZEN_HOME %q", got, zenHome)
	}

	yamlContent := `repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/mono
`
	if err := os.WriteFile(filepath.Join(zenHome, "config.yaml"), []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RepoFullName("mono") != "chainguard-dev/mono" {
		t.Fatal("Load() should read $ZEN_HOME/config.yaml")
	}
	if _, err := os.Stat(filepath.Join(home, ".zen")); !os.IsNotExist(err) {
		t.Fatal("ZEN_HOME must not create ~/.zen")
	}
}

func TestEnsureDirs(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("ZEN_HOME", "")

	err := EnsureDirs()
	if err != nil {
		t.Fatalf("EnsureDirs() error: %v", err)
	}

	stateDir := filepath.Join(tmpDir, ".zen", "state")
	if _, err := os.Stat(stateDir); os.IsNotExist(err) {
		t.Error("state dir was not created")
	}
}

func TestExpandPaths(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	cfg := &Config{
		Repos: map[string]RepoConfig{
			"test": {FullName: "org/test", BasePath: "~/git/test"},
		},
	}
	cfg.expandPaths()

	expected := filepath.Join(tmpDir, "git/test")
	if cfg.Repos["test"].BasePath != expected {
		t.Errorf("expandPaths: got %q, want %q", cfg.Repos["test"].BasePath, expected)
	}
}

func TestLoadIgnoreDrafts(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want bool
	}{
		{
			name: "omitted defaults to false",
			yaml: `repos:
  m:
    full_name: o/m
    base_path: /tmp/m
`,
			want: false,
		},
		{
			name: "explicit true",
			yaml: `repos:
  m:
    full_name: o/m
    base_path: /tmp/m
ignore_drafts: true
`,
			want: true,
		},
		{
			name: "explicit false",
			yaml: `repos:
  m:
    full_name: o/m
    base_path: /tmp/m
ignore_drafts: false
`,
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)
			zenDir := filepath.Join(tmpDir, ".zen")
			os.MkdirAll(zenDir, 0o755)
			os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(tt.yaml), 0o644)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error: %v", err)
			}
			if cfg.IgnoreDrafts != tt.want {
				t.Errorf("IgnoreDrafts = %v, want %v", cfg.IgnoreDrafts, tt.want)
			}
		})
	}
}

func TestLoadKeepSessionsOnDelete(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want bool
	}{
		{
			name: "omitted defaults to false",
			yaml: `repos:
  m:
    full_name: o/m
    base_path: /tmp/m
`,
			want: false,
		},
		{
			name: "explicit true",
			yaml: `repos:
  m:
    full_name: o/m
    base_path: /tmp/m
keep_sessions_on_delete: true
`,
			want: true,
		},
		{
			name: "explicit false",
			yaml: `repos:
  m:
    full_name: o/m
    base_path: /tmp/m
keep_sessions_on_delete: false
`,
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)
			zenDir := filepath.Join(tmpDir, ".zen")
			os.MkdirAll(zenDir, 0o755)
			os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(tt.yaml), 0o644)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error: %v", err)
			}
			if cfg.KeepSessionsOnDelete != tt.want {
				t.Errorf("KeepSessionsOnDelete = %v, want %v", cfg.KeepSessionsOnDelete, tt.want)
			}
		})
	}
}

func TestWatchConfigDefaults(t *testing.T) {
	w := WatchConfig{}

	if d := w.DispatchIntervalDuration(); d.String() != "10s" {
		t.Errorf("DispatchIntervalDuration default = %v, want 10s", d)
	}
	if d := w.CleanupIntervalDuration(); d.String() != "1h0m0s" {
		t.Errorf("CleanupIntervalDuration default = %v, want 1h0m0s", d)
	}
	if n := w.GetCleanupAfterDays(); n != 5 {
		t.Errorf("GetCleanupAfterDays default = %d, want 5", n)
	}
	if d := w.CleanupAfterMergeDuration(); d != time.Hour {
		t.Errorf("CleanupAfterMergeDuration default = %v, want 1h0m0s", d)
	}
	if n := w.GetConcurrency(); n != 2 {
		t.Errorf("GetConcurrency default = %d, want 2", n)
	}
	if n := w.GetMaxRetries(); n != 5 {
		t.Errorf("GetMaxRetries default = %d, want 5", n)
	}
}

func TestWatchConfigCustom(t *testing.T) {
	w := WatchConfig{
		DispatchInterval: "30s",
		CleanupInterval:  "2h",
		CleanupAfterDays: 10,
		Concurrency:      4,
		MaxRetries:       3,
	}

	if d := w.DispatchIntervalDuration(); d.String() != "30s" {
		t.Errorf("DispatchIntervalDuration = %v, want 30s", d)
	}
	if d := w.CleanupIntervalDuration(); d.String() != "2h0m0s" {
		t.Errorf("CleanupIntervalDuration = %v, want 2h0m0s", d)
	}
	if n := w.GetCleanupAfterDays(); n != 10 {
		t.Errorf("GetCleanupAfterDays = %d, want 10", n)
	}
	if n := w.GetConcurrency(); n != 4 {
		t.Errorf("GetConcurrency = %d, want 4", n)
	}
	if n := w.GetMaxRetries(); n != 3 {
		t.Errorf("GetMaxRetries = %d, want 3", n)
	}
}

func TestSlackConfigDefaults(t *testing.T) {
	s := SlackConfig{}

	if got := s.GetEmoji(); got != "claudecode" {
		t.Errorf("GetEmoji default = %q, want %q", got, "claudecode")
	}
	if got := s.GetAckReaction(); got != "eyes" {
		t.Errorf("GetAckReaction default = %q, want %q", got, "eyes")
	}
	if got := s.GetDoneEmoji(); got != "done_check" {
		t.Errorf("GetDoneEmoji default = %q, want %q", got, "done_check")
	}
	if d := s.PollIntervalDuration(); d.String() != "5m0s" {
		t.Errorf("PollIntervalDuration default = %v, want 5m0s", d)
	}
}

func TestSlackConfigCustom(t *testing.T) {
	s := SlackConfig{
		Emoji:        "eyes-on-this",
		AckReaction:  "raised_hands",
		PollInterval: "90s",
		DoneEmoji:    "white_check_mark",
	}

	if got := s.GetEmoji(); got != "eyes-on-this" {
		t.Errorf("GetEmoji = %q, want %q", got, "eyes-on-this")
	}
	if got := s.GetAckReaction(); got != "raised_hands" {
		t.Errorf("GetAckReaction = %q, want %q", got, "raised_hands")
	}
	if got := s.GetDoneEmoji(); got != "white_check_mark" {
		t.Errorf("GetDoneEmoji = %q, want %q", got, "white_check_mark")
	}
	if d := s.PollIntervalDuration(); d.String() != "1m30s" {
		t.Errorf("PollIntervalDuration = %v, want 1m30s", d)
	}
}

func TestRepoFullNames(t *testing.T) {
	cfg := &Config{
		Repos: map[string]RepoConfig{
			"tools":   {FullName: "owner/tools"},
			"mono":    {FullName: "chainguard-dev/mono"},
			"nofull":  {},
			"another": {FullName: "owner/another"},
		},
	}

	got := cfg.RepoFullNames()
	want := []string{"chainguard-dev/mono", "owner/another", "owner/tools"}
	if len(got) != len(want) {
		t.Fatalf("RepoFullNames() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("RepoFullNames() = %v, want %v (sorted, no empty full_name)", got, want)
		}
	}
}

func TestRepoFullNames_empty(t *testing.T) {
	cfg := &Config{}
	if got := cfg.RepoFullNames(); len(got) != 0 {
		t.Fatalf("RepoFullNames() = %v, want empty", got)
	}
}

func TestCleanupAfterMergeDuration(t *testing.T) {
	tests := []struct {
		value string
		want  time.Duration
	}{
		{"", time.Hour},
		{"30m", 30 * time.Minute},
		{"2h", 2 * time.Hour},
		{"0s", 0},
		{"-1h", time.Hour},
		{"soon", time.Hour},
		{"5", time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			w := WatchConfig{CleanupAfterMerge: tt.value}
			if got := w.CleanupAfterMergeDuration(); got != tt.want {
				t.Errorf("CleanupAfterMergeDuration(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestLoadCleanupAfterMerge(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("ZEN_HOME", "")
	zenDir := filepath.Join(tmpDir, ".zen")
	if err := os.MkdirAll(zenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// cleanup_after_days is deprecated but must keep loading.
	yaml := `repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/test
watch:
  cleanup_after_merge: "90m"
  cleanup_after_days: 7
`
	if err := os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if d := cfg.Watch.CleanupAfterMergeDuration(); d != 90*time.Minute {
		t.Errorf("CleanupAfterMergeDuration = %v, want 1h30m0s", d)
	}
	if cfg.Watch.CleanupAfterDays != 7 {
		t.Errorf("CleanupAfterDays = %d, want 7", cfg.Watch.CleanupAfterDays)
	}
}

func TestEquivalent(t *testing.T) {
	parse := func(t *testing.T, s string) *Config {
		t.Helper()
		c, err := Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	base := "repos:\n  a:\n    full_name: o/a\n    base_path: /p\nterminal: tmux\n"
	tests := []struct {
		name  string
		other string
		want  bool
	}{
		{"identical", base, true},
		{"defaults spelled out", base + "poll_interval: 5m\nagent: claude\nclaude_bin: claude\nwatch:\n  dispatch_interval: 10s\n  concurrency: 2\n  max_retries: 5\nslack:\n  emoji: claudecode\n", true},
		{"same duration written differently", base + "poll_interval: 300s\nwatch:\n  cleanup_after_merge: 60m\n", true},
		{"empty lists", base + "authors: []\nwatch_paths: []\nnotify:\n  command: \"\"\n  events: []\n", true},
		{"different notify command", base + "notify:\n  command: echo hi\n", false},
		{"deprecated key", base + "watch:\n  cleanup_after_days: 9\n", true},
		{"default layout spelled out", base + "worktree_layout: sibling\n", true},
		{"different layout", base + "worktree_layout: nested\n", false},
		{"different value", base + "poll_interval: 10m\n", false},
		{"different authors", base + "authors: [alice]\n", false},
		{"different repo", "repos:\n  a:\n    full_name: o/b\n    base_path: /p\nterminal: tmux\n", false},
		{"digest enabled", base + "watch:\n  digest_interval: 2h\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parse(t, base).Equivalent(parse(t, tt.other)); got != tt.want {
				t.Errorf("Equivalent = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestLoadWorktreeLayout(t *testing.T) {
	tests := []struct {
		name    string
		extra   string
		want    string
		wantErr bool
	}{
		{"default is sibling", "", LayoutSibling, false},
		{"explicit sibling", "worktree_layout: sibling\n", LayoutSibling, false},
		{"nested", "worktree_layout: nested\n", LayoutNested, false},
		{"invalid global rejected", "worktree_layout: inside\n", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Setenv("HOME", tmpDir)

			zenDir := filepath.Join(tmpDir, ".zen")
			os.MkdirAll(zenDir, 0o755)

			yamlContent := `repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/mono
` + tt.extra
			os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(yamlContent), 0o644)

			cfg, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got := cfg.WorktreeLayoutFor("mono"); got != tt.want {
				t.Errorf("WorktreeLayoutFor() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A per-repo layout is the escape hatch for a repo where nesting is wrong,
// so it has to win over the global default and be validated just as strictly.
func TestLoadWorktreeLayoutPerRepo(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	zenDir := filepath.Join(tmpDir, ".zen")
	os.MkdirAll(zenDir, 0o755)
	os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(`worktree_layout: nested
repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/mono
  os:
    full_name: wolfi-dev/os
    base_path: /tmp/os
    worktree_layout: sibling
`), 0o644)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.WorktreeLayoutFor("mono"); got != LayoutNested {
		t.Errorf("WorktreeLayoutFor(\"mono\") = %q, want %q (inherits global)", got, LayoutNested)
	}
	if got := cfg.WorktreeLayoutFor("os"); got != LayoutSibling {
		t.Errorf("WorktreeLayoutFor(\"os\") = %q, want %q (per-repo override)", got, LayoutSibling)
	}
	if got := cfg.WorktreeLayoutFor("unconfigured"); got != LayoutNested {
		t.Errorf("WorktreeLayoutFor(unknown repo) = %q, want the global %q", got, LayoutNested)
	}
}

func TestLoadWorktreeLayoutPerRepoInvalid(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	zenDir := filepath.Join(tmpDir, ".zen")
	os.MkdirAll(zenDir, 0o755)
	os.WriteFile(filepath.Join(zenDir, "config.yaml"), []byte(`repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: /tmp/mono
    worktree_layout: inside
`), 0o644)

	if _, err := Load(); err == nil {
		t.Fatal("Load() succeeded with an invalid per-repo worktree_layout")
	}
}

// A repo's worktree_layout that only restates the global one changes nothing,
// so zen setup must not see it as a different config.
func TestEquivalentRepoLayoutInheritsGlobal(t *testing.T) {
	inherit, err := Parse([]byte("worktree_layout: nested\nrepos:\n  a:\n    full_name: o/a\n    base_path: /p\n"))
	if err != nil {
		t.Fatal(err)
	}
	explicit, err := Parse([]byte("worktree_layout: nested\nrepos:\n  a:\n    full_name: o/a\n    base_path: /p\n    worktree_layout: nested\n"))
	if err != nil {
		t.Fatal(err)
	}
	override, err := Parse([]byte("worktree_layout: nested\nrepos:\n  a:\n    full_name: o/a\n    base_path: /p\n    worktree_layout: sibling\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !inherit.Equivalent(explicit) {
		t.Error("a repo layout equal to the global one should be equivalent to leaving it unset")
	}
	if inherit.Equivalent(override) {
		t.Error("a repo layout that overrides the global one should not be equivalent")
	}
}

// With no layout set anywhere -- and for a repo that is not configured at
// all -- the effective layout is the sibling default.
func TestWorktreeLayoutForFallsBackToSibling(t *testing.T) {
	cfg := &Config{Repos: map[string]RepoConfig{
		"mono": {FullName: "chainguard-dev/mono", BasePath: "/tmp/mono"},
	}}
	for _, repo := range []string{"mono", "not-configured"} {
		if got := cfg.WorktreeLayoutFor(repo); got != LayoutSibling {
			t.Errorf("WorktreeLayoutFor(%q) = %q, want %q", repo, got, LayoutSibling)
		}
	}
}

func TestLoadNotifyEvents(t *testing.T) {
	for _, tt := range []struct {
		events  string
		wantErr bool
	}{
		{"[session-waiting, digest]", false},
		{"[]", false},
		{"[session-wating]", true},
	} {
		dir := t.TempDir()
		t.Setenv("ZEN_HOME", dir)
		yml := "notify:\n  command: echo hi\n  events: " + tt.events + "\n"
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yml), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Load()
		if (err != nil) != tt.wantErr {
			t.Errorf("events %s: Load() error = %v, wantErr %v", tt.events, err, tt.wantErr)
		}
		if err != nil && !strings.Contains(err.Error(), "invalid notify event") {
			t.Errorf("events %s: Load() error = %v, want an invalid event error", tt.events, err)
		}
	}
}

func TestTmuxConfig(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	var c TmuxConfig
	if got := c.GetAgentsWindowDir(); got != "/home/u/git" {
		t.Errorf("default agents dir = %q", got)
	}
	c.AgentsWindowDir = "~/src/work"
	if got := c.GetAgentsWindowDir(); got != "/home/u/src/work" {
		t.Errorf("agents dir = %q", got)
	}
	c.AgentsWindowDir = "/srv/code"
	if got := c.GetAgentsWindowDir(); got != "/srv/code" {
		t.Errorf("absolute agents dir = %q", got)
	}

	// The first-window command is opt-in: unset types nothing.
	dir := t.TempDir()
	t.Setenv("ZEN_HOME", dir)
	yml := "tmux:\n  agents_window: true\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Tmux.FirstWindow("zen"); got != "" {
		t.Errorf("unset first_window_command gave %q, want none", got)
	}
	if got := (TmuxConfig{FirstWindowCommand: "zen inbox"}).FirstWindow("/opt/bin/zen"); got != "/opt/bin/zen inbox" {
		t.Errorf("first window = %q, want zen's full path", got)
	}
	if !cfg.Tmux.AgentsWindow {
		t.Error("agents_window: true did not load")
	}
}

func TestLoadTerminalEvents(t *testing.T) {
	for _, tt := range []struct {
		events      string
		wantUnknown []string
	}{
		{"[stop, stop_failure, permission_prompt, idle_prompt]", nil},
		{"[]", nil},
		// Unknown values load, so a new Claude type works, but are reported.
		{"[stop, permision_prompt]", []string{"permision_prompt"}},
	} {
		dir := t.TempDir()
		t.Setenv("ZEN_HOME", dir)
		yml := "notify:\n  terminal_events: " + tt.events + "\n"
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yml), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load()
		if err != nil {
			t.Fatalf("terminal_events %s: Load() = %v", tt.events, err)
		}
		if got := cfg.Notify.UnknownTerminalEvents(); !slices.Equal(got, tt.wantUnknown) {
			t.Errorf("terminal_events %s: unknown = %q, want %q", tt.events, got, tt.wantUnknown)
		}
	}
}

func TestTerminalNotifyDefaultsOff(t *testing.T) {
	var n NotifyConfig
	if n.TerminalEnabled() {
		t.Error("notify.terminal unset = on, want off until zen setup tmux turns it on")
	}
	on, off := true, false
	if !(NotifyConfig{Terminal: &on}).TerminalEnabled() || (NotifyConfig{Terminal: &off}).TerminalEnabled() {
		t.Error("an explicit notify.terminal is not honored")
	}
}

func TestEnableTerminalNotify(t *testing.T) {
	write := func(content string) string {
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, tc := range map[string]struct {
		in      string
		changed bool
		want    string // substring of the result
	}{
		"no notify section": {"# mine\nterminal: tmux\n", true, "notify:\n    terminal: true"},
		"notify without it": {"notify:\n  command: echo hi\n", true, "terminal: true"},
		"explicitly false":  {"notify:\n  terminal: false\n", false, "terminal: false"},
		"already true":      {"notify:\n  terminal: true\n", false, "terminal: true"},
	} {
		t.Run(name, func(t *testing.T) {
			p := write(tc.in)
			changed, err := EnableTerminalNotify(p)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(p)
			if changed != tc.changed || !strings.Contains(string(got), tc.want) {
				t.Errorf("changed = %v, file:\n%s\nwant changed = %v and %q", changed, got, tc.changed, tc.want)
			}
			if tc.in[0] == '#' && !strings.Contains(string(got), "# mine") {
				t.Errorf("comment lost:\n%s", got)
			}
		})
	}
	if changed, err := EnableTerminalNotify(filepath.Join(t.TempDir(), "missing.yaml")); changed || err != nil {
		t.Errorf("missing file = %v, %v, want no change and no error", changed, err)
	}
}

func TestEnableTerminalNotifyErrors(t *testing.T) {
	write := func(content string) string {
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, path := range map[string]string{
		"unreadable":       t.TempDir(), // a directory
		"not yaml":         write("notify: [unclosed\n"),
		"not a mapping":    write("- a\n- b\n"),
		"notify not a map": write("notify: yes please\n"),
	} {
		if changed, err := EnableTerminalNotify(path); changed || err == nil {
			t.Errorf("%s: = %v, %v, want an error and no change", name, changed, err)
		}
	}
	// An empty notify: key is a null value, which is filled in.
	p := write("notify:\n")
	if changed, err := EnableTerminalNotify(p); !changed || err != nil {
		t.Errorf("null notify = %v, %v, want a change", changed, err)
	}
	if got, _ := os.ReadFile(p); !strings.Contains(string(got), "terminal: true") {
		t.Errorf("null notify not filled in:\n%s", got)
	}
	// An unwritable file is an error.
	ro := write("repos: {}\n")
	os.Chmod(ro, 0o400)
	if os.Geteuid() != 0 {
		if _, err := EnableTerminalNotify(ro); err == nil {
			t.Error("read-only file: want a write error")
		}
	}
}

func TestLoadTerminalSequence(t *testing.T) {
	for seq, wantErr := range map[string]bool{"osc9": false, "osc777": false, "auto": false, "osc99": true} {
		dir := t.TempDir()
		t.Setenv("ZEN_HOME", dir)
		yml := "notify:\n  terminal_sequence: " + seq + "\n"
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yml), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Load()
		if (err != nil) != wantErr {
			t.Errorf("terminal_sequence %s: Load() = %v, wantErr %v", seq, err, wantErr)
		}
	}
	if got := (NotifyConfig{}).GetTerminalSequence(); got != tmux.SequenceAuto {
		t.Errorf("default sequence = %q, want auto", got)
	}
}
