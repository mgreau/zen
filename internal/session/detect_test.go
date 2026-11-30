package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestPathToClaudeProject(t *testing.T) {
	// Non-existent paths cannot be symlink-resolved and are munged literally.
	tests := []struct {
		path string
		want string
	}{
		{"/Users/maxime/git/mono-pr-123", "-Users-maxime-git-mono-pr-123"},
		{"/Users/alice/code/repo", "-Users-alice-code-repo"},
		{"/Users/alice/code/my_feature.v2", "-Users-alice-code-my-feature-v2"},
		{"/Users/alice/code/repo worktree", "-Users-alice-code-repo-worktree"},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got := pathToClaudeProject(tt.path)
			if got != tt.want {
				t.Errorf("pathToClaudeProject(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestPathToClaudeProjectResolvesSymlinks(t *testing.T) {
	// Claude Code munges the symlink-resolved path (on macOS, a session in
	// /tmp/foo lives under -private-tmp-foo). Reproduce with our own link.
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	if got, want := pathToClaudeProject(link), pathToClaudeProject(real); got != want {
		t.Errorf("pathToClaudeProject(%q) = %q, want resolved form %q", link, got, want)
	}
}

func TestFormatSize(t *testing.T) {
	tests := []struct {
		bytes int64
		want  string
	}{
		{500, "500B"},
		{1025, "1KB"},
		{1048577, "1MB"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got := formatSize(tt.bytes)
			if got != tt.want {
				t.Errorf("formatSize(%d) = %q, want %q", tt.bytes, got, tt.want)
			}
		})
	}
}

func TestFindSessionsWithFixture(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	// Create a fake Claude projects directory. Derive its name the way
	// FindSessions does: /tmp resolves to /private/tmp on macOS.
	projectDir := ProjectDirPath("/tmp/fakeworktree")
	os.MkdirAll(projectDir, 0o755)

	// Write some fake session files
	os.WriteFile(filepath.Join(projectDir, "abc123.jsonl"), []byte(`{"type":"test"}`), 0o644)
	os.WriteFile(filepath.Join(projectDir, "def456.jsonl"), []byte(`{"type":"test2"}`), 0o644)
	os.WriteFile(filepath.Join(projectDir, "readme.md"), []byte("not a session"), 0o644)

	sessions, err := FindSessions("/tmp/fakeworktree")
	if err != nil {
		t.Fatalf("FindSessions() error: %v", err)
	}

	if len(sessions) != 2 {
		t.Fatalf("FindSessions() returned %d sessions, want 2", len(sessions))
	}

	// Verify sessions have IDs (without .jsonl)
	ids := map[string]bool{}
	for _, s := range sessions {
		ids[s.ID] = true
	}
	if !ids["abc123"] || !ids["def456"] {
		t.Errorf("sessions IDs = %v, want abc123 and def456", ids)
	}
}

func TestParseSessionDetailFull(t *testing.T) {
	tmpDir := t.TempDir()
	sessionFile := filepath.Join(tmpDir, "test-session.jsonl")

	content := `{"type":"system"}
{"message":{"model":"claude-opus-4-6","usage":{"input_tokens":1000,"output_tokens":200,"cache_creation_input_tokens":500,"cache_read_input_tokens":300}}}
{"message":{"model":"claude-opus-4-6","usage":{"input_tokens":2000,"output_tokens":400,"cache_creation_input_tokens":0,"cache_read_input_tokens":800}}}
{"type":"result"}
`
	os.WriteFile(sessionFile, []byte(content), 0o644)

	model, tokens, err := ParseSessionDetailFull(sessionFile)
	if err != nil {
		t.Fatalf("ParseSessionDetailFull() error: %v", err)
	}

	if model != "claude-opus-4-6" {
		t.Errorf("model = %q, want %q", model, "claude-opus-4-6")
	}
	if tokens.InputTokens != 3000 {
		t.Errorf("InputTokens = %d, want 3000", tokens.InputTokens)
	}
	if tokens.OutputTokens != 600 {
		t.Errorf("OutputTokens = %d, want 600", tokens.OutputTokens)
	}
	if tokens.CacheCreationInputTokens != 500 {
		t.Errorf("CacheCreationInputTokens = %d, want 500", tokens.CacheCreationInputTokens)
	}
	if tokens.CacheReadInputTokens != 1100 {
		t.Errorf("CacheReadInputTokens = %d, want 1100", tokens.CacheReadInputTokens)
	}
}

func TestParseSessionDetailTail(t *testing.T) {
	tmpDir := t.TempDir()
	sessionFile := filepath.Join(tmpDir, "test-session.jsonl")

	content := `{"message":{"model":"claude-sonnet-4-5-20250929","usage":{"input_tokens":500,"output_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}
`
	os.WriteFile(sessionFile, []byte(content), 0o644)

	model, tokens, err := ParseSessionDetailTail(sessionFile)
	if err != nil {
		t.Fatalf("ParseSessionDetailTail() error: %v", err)
	}

	if model != "claude-sonnet-4-5-20250929" {
		t.Errorf("model = %q, want %q", model, "claude-sonnet-4-5-20250929")
	}
	if tokens.InputTokens != 500 {
		t.Errorf("InputTokens = %d, want 500", tokens.InputTokens)
	}
}

func TestFormatTokenCount(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{0, "0"},
		{500, "500"},
		{1000, "1.0K"},
		{12500, "12.5K"},
		{1000000, "1.0M"},
		{3500000, "3.5M"},
	}
	for _, tt := range tests {
		got := FormatTokenCount(tt.n)
		if got != tt.want {
			t.Errorf("FormatTokenCount(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestShortenModel(t *testing.T) {
	tests := []struct {
		model string
		want  string
	}{
		{"claude-opus-4-6", "opus-4-6"},
		{"claude-sonnet-4-5-20250929", "sonnet-4-5"},
		{"claude-haiku-4-5-20251001", "haiku-4-5"},
		{"unknown-model", "unknown-model"},
	}
	for _, tt := range tests {
		got := ShortenModel(tt.model)
		if got != tt.want {
			t.Errorf("ShortenModel(%q) = %q, want %q", tt.model, got, tt.want)
		}
	}
}

// TestIsProcessRunningInWorktree_MatchesFreshSessionByCwd reproduces the bug
// this function fixes: a freshly launched agent process (no --resume flag)
// never carries its own session ID in argv, so the old sessionID-only check
// always reported "not running" for brand-new sessions. Matching on cwd
// instead works from the very first scan.
func TestIsProcessRunningInWorktree_MatchesFreshSessionByCwd(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("pgrep not available")
	}
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof not available")
	}

	dir := t.TempDir()
	cmd := exec.Command("sleep", "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting sleep: %v", err)
	}
	defer cmd.Process.Kill()

	// Give lsof a moment to see the new process's cwd.
	deadline := time.Now().Add(3 * time.Second)
	var got bool
	for time.Now().Before(deadline) {
		// "sleep-not-a-real-session-id" stands in for a fresh session's ID:
		// it never appears in argv, so a match here can only come from the
		// cwd check, not the sessionID fallback.
		got = IsProcessRunningInWorktree("sleep", "sleep-not-a-real-session-id", dir)
		if got {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !got {
		t.Error("IsProcessRunningInWorktree() = false, want true for a live process with matching cwd")
	}

	if got := IsProcessRunningInWorktree("sleep", "sleep-not-a-real-session-id", t.TempDir()); got {
		t.Error("IsProcessRunningInWorktree() = true for an unrelated worktree, want false")
	}
}

func TestIsProcessRunningInWorktree_NoMatchReturnsFalse(t *testing.T) {
	if got := IsProcessRunningInWorktree("definitely-not-a-real-binary-name", "", "/nonexistent"); got {
		t.Error("IsProcessRunningInWorktree() = true, want false for no matching process and empty sessionID")
	}
}

func TestFormatAge(t *testing.T) {
	now := time.Now()

	tests := []struct {
		t    time.Time
		want string
	}{
		{now.Add(-10 * time.Second), "just now"},
		{now.Add(-5 * time.Minute), "5m ago"},
		{now.Add(-3 * time.Hour), "3h ago"},
		{now.Add(-48 * time.Hour), "2d ago"},
	}
	for _, tt := range tests {
		got := FormatAge(tt.t)
		if got != tt.want {
			t.Errorf("FormatAge(%v) = %q, want %q", tt.t, got, tt.want)
		}
	}
}

// TestPathToClaudeProjectLong pins Claude Code's handling of long paths: the
// munged name is cut at 200 and a base-36 hash of the raw path is appended.
// The expected value comes from the same algorithm checked against a
// directory Claude Code 2.1.329 created for a 223-character path.
func TestPathToClaudeProjectLong(t *testing.T) {
	// The hash input is the resolved path; test it directly so the result
	// does not depend on whether the host's /home is a symlink.
	path := "/home/dev/git/" + strings.Repeat("service-", 30)
	if got := claudePathHash(utf16.Encode([]rune(path))); got != "xfag08" {
		t.Errorf("claudePathHash = %q, want xfag08", got)
	}

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	long := filepath.Join(base, strings.Repeat("service-", 30))
	got := pathToClaudeProject(long)
	munged := mungePath(long)
	if want := munged[:200] + "-" + claudePathHash(utf16.Encode([]rune(long))); got != want || len(munged) <= 200 {
		t.Errorf("pathToClaudeProject(long) = %q, want %q", got, want)
	}
	short := filepath.Join(base, "app")
	if got := pathToClaudeProject(short); got != mungePath(short) {
		t.Errorf("short path got a hash: %q", got)
	}
}

// TestPathToClaudeProjectAfterRemoval checks that a worktree under a
// symlinked base maps to the same project directory after the worktree is
// removed, so delete can still clean its sessions.
func TestPathToClaudeProjectAfterRemoval(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	wt := filepath.Join(real, "app-feature")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	viaLink := filepath.Join(link, "app-feature")
	before := pathToClaudeProject(viaLink)
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if after := pathToClaudeProject(viaLink); after != before {
		t.Errorf("after removal %q, before %q", after, before)
	}
}

// TestFindSessionsSkipsOtherDirectoriesSharingTheName covers the lossy
// project name: app-my_feature and app-my-feature share one directory.
func TestFindSessionsSkipsOtherDirectoriesSharingTheName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mine := filepath.Join(home, "app-my_feature")
	other := filepath.Join(home, "app-my-feature")
	for _, d := range []string{mine, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	proj := ProjectDirPath(mine)
	if proj != ProjectDirPath(other) {
		t.Fatal("fixture: expected the two paths to share a project directory")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(proj, 0o700))
	must(os.MkdirAll(filepath.Join(mine, "sub"), 0o755))
	must(os.WriteFile(filepath.Join(proj, "mine.jsonl"), []byte(`{"type":"mode"}`+"\n"+`{"type":"user","cwd":"`+mine+`"}`+"\n"), 0o600))
	must(os.WriteFile(filepath.Join(proj, "theirs.jsonl"), []byte(`{"type":"user","cwd":"`+other+`"}`+"\n"), 0o600))
	must(os.WriteFile(filepath.Join(proj, "fresh.jsonl"), []byte(`{"type":"mode"}`+"\n"), 0o600))
	must(os.WriteFile(filepath.Join(proj, "sub.jsonl"), []byte(`{"type":"user","cwd":"`+mine+`/sub"}`+"\n"), 0o600))

	sessions, _ := FindSessions(mine)
	ids := map[string]bool{}
	for _, s := range sessions {
		ids[s.ID] = true
	}
	if !ids["mine"] || !ids["fresh"] || !ids["sub"] || ids["theirs"] {
		t.Errorf("FindSessions(mine) = %v, want mine, fresh and sub, not theirs", ids)
	}
}

func TestProcessNames(t *testing.T) {
	tests := []struct {
		bin  string
		want []string
	}{
		{"claude", []string{"claude", ".claude-wrapped"}},
		{"codex", []string{"codex", ".codex-wrapped"}},
		{".claude-wrapped", []string{".claude-wrapped"}},
		{"", []string{""}},
	}
	for _, tt := range tests {
		got := processNames(tt.bin)
		if strings.Join(got, ",") != strings.Join(tt.want, ",") {
			t.Errorf("processNames(%q) = %q, want %q", tt.bin, got, tt.want)
		}
	}
}
