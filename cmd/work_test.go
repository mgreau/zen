package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/config"
)

func TestValidateWorkBranch(t *testing.T) {
	tests := []struct {
		branch    string
		wantError bool
	}{
		{"feature", false},
		{"DEV-123-feature", false},
		{"", true},
		{"-feature", true},
		{"mgreau/feature", true},
		{"nested/feature", true},
		{"two words", true},
		{" feature", true},
		{"tab\tname", true},
	}
	for _, test := range tests {
		t.Run(test.branch, func(t *testing.T) {
			err := validateWorkBranch(test.branch)
			if (err != nil) != test.wantError {
				t.Fatalf("validateWorkBranch(%q) error = %v, want error %t", test.branch, err, test.wantError)
			}
		})
	}
}

func TestReadContextFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, n int, fill byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte{fill}, n), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := readContextFile(write("ok", maxContextFileBytes, 'a')); err != nil {
		t.Errorf("file at the limit rejected: %v", err)
	}
	if _, err := readContextFile(write("big", maxContextFileBytes+1, 'a')); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("oversized file: err = %v, want a limit error", err)
	}
	if _, err := readContextFile(write("blank", 5, ' ')); err == nil {
		t.Error("blank file accepted")
	}
	if _, err := readContextFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file accepted")
	}
}

// workNewFixture points cfg at a temporary repo "app" (a clone of a local
// bare origin with a main branch) and resets the zen work new flags.
func workNewFixture(t *testing.T) (base string) {
	t.Helper()
	home := usePromptTestConfig(t)
	// A git process spawned by git (a rebase -x, a hook) exports GIT_DIR and
	// friends, which would point these commands at the wrong repository.
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX"} {
		if v, ok := os.LookupEnv(k); ok {
			os.Unsetenv(k)
			t.Cleanup(func() { os.Setenv(k, v) })
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")

	run := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := c.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v: %s", args, err, out)
		}
	}
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	base = filepath.Join(root, "repos")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	run(root, "init", "-q", "--bare", "-b", "main", origin)
	run(base, "clone", "-q", origin, "app")
	clone := filepath.Join(base, "app")
	if err := os.WriteFile(filepath.Join(clone, "README"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(clone, "add", "README")
	run(clone, "commit", "-q", "-m", "init")
	run(clone, "push", "-q", "origin", "HEAD:main")

	cfg.Repos = map[string]config.RepoConfig{"app": {BasePath: base}}
	oldFlags := [3]string{workNewContextFile, workNewModel, agentFlag}
	oldNoTerm := workNewNoITerm
	t.Cleanup(func() {
		workNewContextFile, workNewModel, agentFlag = oldFlags[0], oldFlags[1], oldFlags[2]
		workNewNoITerm = oldNoTerm
	})
	workNewContextFile, workNewModel, agentFlag = "", "", ""
	workNewNoITerm = true
	return base
}

func TestRunWorkNewContextFile(t *testing.T) {
	base := workNewFixture(t)
	prompt := filepath.Join(t.TempDir(), "handoff.md")
	if err := os.WriteFile(prompt, []byte("# Hand-off\nDo the thing.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	workNewContextFile = prompt

	if err := runWorkNew(nil, []string{"app", "split"}); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(base, "app-split", ".zen", "INITIAL_PROMPT.md")
	got, err := os.ReadFile(staged)
	if err != nil || string(got) != "# Hand-off\nDo the thing.\n" {
		t.Errorf("staged prompt = %q, %v", got, err)
	}

	// Deleting the worktree removes it without --force: an unchanged staged
	// prompt is zen's own file, not local changes.
	oldForce := workDeleteForce
	workDeleteForce = true
	t.Cleanup(func() { workDeleteForce = oldForce })
	if err := runWorkDelete(workDeleteCmd, []string{"app-split"}); err != nil {
		t.Fatalf("runWorkDelete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "app-split")); !os.IsNotExist(err) {
		t.Errorf("worktree still there after delete: %v", err)
	}
}

func TestRunWorkNewContextFileErrors(t *testing.T) {
	workNewFixture(t)
	dir := t.TempDir()
	prompt := filepath.Join(dir, "p.md")
	if err := os.WriteFile(prompt, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	workNewContextFile = prompt
	if err := runWorkNew(nil, []string{"app", "b", "inline prompt"}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("argument plus --context-file: err = %v, want a 'not both' error", err)
	}
	workNewContextFile = filepath.Join(dir, "missing.md")
	if err := runWorkNew(nil, []string{"app", "b"}); err == nil || !strings.Contains(err.Error(), "--context-file") {
		t.Errorf("missing file: err = %v", err)
	}
	workNewContextFile = prompt
	err := runWorkNew(nil, []string{"nope", "b"})
	if err == nil || !strings.Contains(err.Error(), `unknown repo "nope" (configured: app)`) {
		t.Errorf("unknown repo: err = %v, want the configured repos listed", err)
	}
}
