package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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
		{"empty lists", base + "authors: []\nwatch_paths: []\n", true},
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

// writeTestConfig sets HOME to a temp dir and writes the given config.yaml.
// It returns the path to the written file.
func writeTestConfig(t *testing.T, content string) string {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	// Dir() prefers ZEN_HOME; clear it so an ambient value in the developer's
	// shell cannot point these tests at a real config.
	t.Setenv("ZEN_HOME", "")
	zenDir := filepath.Join(tmpDir, ".zen")
	if err := os.MkdirAll(zenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(zenDir, "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAddRepo(t *testing.T) {
	writeTestConfig(t, `# my zen config
repos:
  mono:
    full_name: chainguard-dev/mono
    base_path: ~/git/mono-base
authors:
  - testuser
agent: claude
`)

	home := os.Getenv("HOME")
	added, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: filepath.Join(home, "src")})
	if err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if !added {
		t.Fatal("AddRepo should report the entry as added")
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load after AddRepo: %v", err)
	}
	if got := cfg.RepoFullName("zen"); got != "mgreau/zen" {
		t.Errorf("RepoFullName(zen) = %q, want mgreau/zen", got)
	}
	if got := cfg.RepoBasePath("zen"); got != filepath.Join(home, "src") {
		t.Errorf("RepoBasePath(zen) = %q, want %q", got, filepath.Join(home, "src"))
	}
	if got := cfg.RepoFullName("mono"); got != "chainguard-dev/mono" {
		t.Errorf("existing repo lost: RepoFullName(mono) = %q", got)
	}

	raw, err := os.ReadFile(filepath.Join(home, ".zen", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# my zen config") {
		t.Error("AddRepo should preserve comments in config.yaml")
	}
	if !strings.Contains(string(raw), "base_path: ~/src") {
		t.Errorf("AddRepo should write base_path in ~/ form, got:\n%s", raw)
	}
}

func TestAddRepoIdempotent(t *testing.T) {
	writeTestConfig(t, `repos:
  zen:
    full_name: mgreau/zen
    base_path: ~/src
`)

	// Same repo again, with the base path in absolute form.
	added, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: filepath.Join(os.Getenv("HOME"), "src")})
	if err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if added {
		t.Error("re-adding an identical repo should be a no-op")
	}
}

func TestAddRepoConflicts(t *testing.T) {
	content := `repos:
  zen:
    full_name: mgreau/zen
    base_path: ~/src
`

	t.Run("same short name, different repo", func(t *testing.T) {
		writeTestConfig(t, content)
		if _, err := AddRepo("zen", RepoConfig{FullName: "other/zen", BasePath: "~/git"}); err == nil {
			t.Error("conflicting short name should be an error")
		}
	})

	t.Run("same full name, different short name", func(t *testing.T) {
		writeTestConfig(t, content)
		if _, err := AddRepo("zen2", RepoConfig{FullName: "mgreau/zen", BasePath: "~/git"}); err == nil {
			t.Error("duplicate full name should be an error")
		}
	})

	t.Run("missing config file", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		if _, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"}); err == nil {
			t.Error("AddRepo without a config file should fail")
		}
	})
}

func TestAddRepoNoReposSection(t *testing.T) {
	writeTestConfig(t, `authors:
  - testuser
`)

	added, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"})
	if err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if !added {
		t.Fatal("AddRepo should add to a config with no repos section")
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.RepoFullName("zen"); got != "mgreau/zen" {
		t.Errorf("RepoFullName(zen) = %q, want mgreau/zen", got)
	}
	if len(cfg.Authors) != 1 || cfg.Authors[0] != "testuser" {
		t.Errorf("authors should survive the edit, got %v", cfg.Authors)
	}
}

func TestAddRepoNullReposSection(t *testing.T) {
	writeTestConfig(t, `# top comment
repos:
authors:
  - testuser
`)

	added, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"})
	if err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if !added {
		t.Fatal("AddRepo should add to a config with an empty repos: key")
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.RepoFullName("zen"); got != "mgreau/zen" {
		t.Errorf("RepoFullName(zen) = %q, want mgreau/zen", got)
	}

	raw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".zen", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# top comment") {
		t.Error("comment should survive the edit")
	}
}

func TestAddRepoPreservesFileMode(t *testing.T) {
	path := writeTestConfig(t, "repos:\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"}); err != nil {
		t.Fatalf("AddRepo: %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %o, want 600 preserved", fi.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".config.yaml.tmp-*")); len(left) != 0 {
		t.Errorf("temp files left behind: %v", left)
	}
}

// symlinkedConfig points ~/.zen/config.yaml at a file in a separate
// dotfiles directory, as stow, chezmoi and home-manager do, and returns the
// link and its target.
func symlinkedConfig(t *testing.T, content string, mode os.FileMode) (link, target string) {
	t.Helper()
	link = writeTestConfig(t, "")
	dotfiles := t.TempDir()
	target = filepath.Join(dotfiles, "zen-config.yaml")
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0o644) })
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link, target
}

func TestAddRepoFollowsSymlinkedConfig(t *testing.T) {
	link, target := symlinkedConfig(t, "# dotfiles\nrepos: {}\n", 0o640)

	if _, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"}); err != nil {
		t.Fatalf("AddRepo: %v", err)
	}

	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config.yaml is no longer a symlink (err %v)", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mgreau/zen") || !strings.Contains(string(data), "# dotfiles") {
		t.Errorf("target not edited in place, got:\n%s", data)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o640 {
		t.Errorf("target mode = %o, want 640 preserved", fi.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(link), "*.tmp-*")); len(left) != 0 {
		t.Errorf("temp files left next to the link: %v", left)
	}
}

func TestAddRepoRefusesReadOnlySymlinkTarget(t *testing.T) {
	const content = "repos: {}\n"
	link, target := symlinkedConfig(t, content, 0o444)

	_, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"})
	if err == nil {
		t.Fatal("AddRepo should refuse a read-only symlink target")
	}
	for _, want := range []string{target, "read-only", "full_name: mgreau/zen", "base_path: ~/src"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink must be left in place")
	}
	if data, _ := os.ReadFile(target); string(data) != content {
		t.Errorf("target changed to:\n%s", data)
	}
}

func TestAddRepoRefusesReadOnlyFile(t *testing.T) {
	path := writeTestConfig(t, "repos: {}\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o644) })

	_, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "~/src"})
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("AddRepo error = %v, want a read-only refusal", err)
	}
}

// TestAddRepoConcurrent checks that concurrent registrations do not lose
// each other's entries. Each AddRepo opens its own lock file descriptor, so
// the flock excludes goroutines the same way it excludes processes.
func TestAddRepoConcurrent(t *testing.T) {
	writeTestConfig(t, "repos: {}\n")

	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("repo%d", i)
			if _, err := AddRepo(name, RepoConfig{FullName: "owner/" + name, BasePath: "~/src"}); err != nil {
				t.Errorf("AddRepo(%s): %v", name, err)
			}
		}(i)
	}
	wg.Wait()

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Repos) != n {
		t.Errorf("got %d repos after %d concurrent AddRepo calls, want %d: %v", len(cfg.Repos), n, n, cfg.RepoNames())
	}
}

func TestAddRepoIdempotentAbsolutePath(t *testing.T) {
	writeTestConfig(t, `repos:
  zen:
    full_name: mgreau/zen
    base_path: /opt/src
`)

	added, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "/opt/src"})
	if err != nil {
		t.Fatalf("AddRepo: %v", err)
	}
	if added {
		t.Error("re-adding an identical repo with absolute paths should be a no-op")
	}
}

func TestAddRepo_honoursZenHome(t *testing.T) {
	// AddRepo must write through Dir(), not a hardcoded ~/.zen, so a
	// ZEN_HOME-isolated install (or test harness) is not bypassed.
	writeTestConfig(t, "repos: {}\n")

	zenHome := t.TempDir()
	t.Setenv("ZEN_HOME", zenHome)
	target := filepath.Join(zenHome, "config.yaml")
	if err := os.WriteFile(target, []byte("repos: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := AddRepo("zen", RepoConfig{FullName: "mgreau/zen", BasePath: "/src"}); err != nil {
		t.Fatalf("AddRepo: %v", err)
	}

	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("reading ZEN_HOME config: %v", err)
	}
	if !strings.Contains(string(data), "mgreau/zen") {
		t.Fatalf("repo not written to ZEN_HOME config, got:\n%s", data)
	}
	if home := os.Getenv("HOME"); home != "" {
		if _, err := os.Stat(filepath.Join(home, ".zen", "config.yaml")); err == nil {
			d, _ := os.ReadFile(filepath.Join(home, ".zen", "config.yaml"))
			if strings.Contains(string(d), "mgreau/zen") {
				t.Fatal("AddRepo wrote to ~/.zen despite ZEN_HOME being set")
			}
		}
	}
}

// AddRepo must not write an entry zen setup's strict check would reject:
// zen repo add takes the short name from a directory name, which can hold a
// space.
func TestAddRepoRejectsInvalidNames(t *testing.T) {
	const orig = "repos:\n  mono:\n    full_name: chainguard-dev/mono\n    base_path: ~/git/mono-base\n"
	writeTestConfig(t, orig)
	home := os.Getenv("HOME")
	for _, tc := range []struct{ short, full string }{
		{"my app", "mgreau/zen"},
		{"-zen", "mgreau/zen"},
		{"zen", "zen"},
	} {
		if _, err := AddRepo(tc.short, RepoConfig{FullName: tc.full, BasePath: filepath.Join(home, "src")}); err == nil {
			t.Errorf("AddRepo(%q, %q) succeeded, want an error", tc.short, tc.full)
		}
	}
	raw, err := os.ReadFile(filepath.Join(home, ".zen", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != orig {
		t.Errorf("config changed after rejected AddRepo calls:\n%s", raw)
	}
}
