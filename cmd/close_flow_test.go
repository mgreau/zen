package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/session"
	wt "github.com/mgreau/zen/internal/worktree"
)

func closeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// closeEnv is a repo with worktrees, a private HOME and ZEN_HOME, and a cfg
// pointing at them.
type closeEnv struct {
	root, origin, home string
}

func newCloseEnv(t *testing.T) *closeEnv {
	t.Helper()
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	e := &closeEnv{root: root, origin: filepath.Join(root, "app"), home: filepath.Join(root, "home")}
	if err := os.MkdirAll(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", e.home)
	t.Setenv("ZEN_HOME", filepath.Join(e.home, ".zen"))
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")

	closeGit(t, root, "init", "-q", "-b", "main", e.origin)
	closeGit(t, e.origin, "config", "user.email", "t@example.com")
	closeGit(t, e.origin, "config", "user.name", "T")
	closeGit(t, e.origin, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(e.origin, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	closeGit(t, e.origin, "add", "f")
	closeGit(t, e.origin, "commit", "-q", "-m", "init")

	origCfg, origForce := cfg, closeForce
	cfg = &config.Config{Repos: map[string]config.RepoConfig{"app": {FullName: "o/app", BasePath: root}}}
	closeForce = true
	t.Cleanup(func() { cfg, closeForce = origCfg, origForce })
	return e
}

// addWorktree makes a worktree named name, directly under the base path.
func (e *closeEnv) addWorktree(t *testing.T, name, branch string) string {
	t.Helper()
	path := filepath.Join(e.root, name)
	closeGit(t, e.origin, "worktree", "add", "-q", "-b", branch, path)
	return path
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestRunWorkClose(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")

	if err := runWorkClose(nil, []string{"app-feature"}); err != nil {
		t.Fatalf("runWorkClose() = %v", err)
	}
	if exists(path) {
		t.Error("the worktree is still there after close")
	}
	if err := runWorkClose(nil, []string{"app-feature"}); err == nil || !strings.Contains(err.Error(), "no worktree found") {
		t.Errorf("closing a closed worktree = %v, want no worktree found", err)
	}
}

func TestRunWorkCloseByPathRefusesLocalChanges(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	if err := os.WriteFile(filepath.Join(path, "notes"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runWorkClose(nil, []string{path})
	if !errors.Is(err, wt.ErrWorktreeDirty) || !strings.Contains(err.Error(), "nothing was closed") {
		t.Errorf("runWorkClose(dirty) = %v, want ErrWorktreeDirty and nothing closed", err)
	}
	if !exists(path) {
		t.Error("a dirty worktree was removed")
	}
}

func TestCloseNeedsConfirmationWithoutATerminal(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	closeForce = false
	if err := runWorkClose(nil, []string{"app-feature"}); err == nil || !strings.Contains(err.Error(), "needs a confirmation") {
		t.Errorf("runWorkClose() = %v, want a confirmation error", err)
	}
	if !exists(path) {
		t.Error("the worktree was removed without confirmation")
	}
}

func TestRunWorkCloseFromInsideTheWorktree(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	sub := filepath.Join(path, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(sub)
	match, err := findWorktreeAtCwd()
	if err != nil || match.Name != "app-feature" {
		t.Fatalf("findWorktreeAtCwd() = %+v, %v, want app-feature", match, err)
	}
	if !cwdIn(path) || cwdIn(e.origin) {
		t.Errorf("cwdIn: worktree=%v origin=%v, want true and false", cwdIn(path), cwdIn(e.origin))
	}
	// Outside tmux there is no window to close, and the caller may be the
	// agent itself, so close refuses.
	if err := runWorkClose(nil, nil); err == nil || !strings.Contains(err.Error(), "run close from outside") {
		t.Errorf("runWorkClose() from inside = %v, want a refusal", err)
	}
	if !exists(path) {
		t.Error("the worktree was removed from under its caller")
	}

	t.Chdir(e.root)
	if _, err := findWorktreeAtCwd(); err == nil || !strings.Contains(err.Error(), "not inside a zen worktree") {
		t.Errorf("findWorktreeAtCwd() outside = %v", err)
	}
}

func TestRunReviewClose(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-pr-5", "pr-5")
	head := closeGit(t, path, "rev-parse", "HEAD")
	orig := lookupPRHead
	t.Cleanup(func() { lookupPRHead = orig })

	if err := runReviewClose(nil, []string{"x"}); err == nil || !strings.Contains(err.Error(), "invalid PR number") {
		t.Errorf("runReviewClose(x) = %v", err)
	}
	if err := runReviewClose(nil, []string{"9"}); err == nil || !strings.Contains(err.Error(), "no PR review worktree for #9") {
		t.Errorf("runReviewClose(9) = %v", err)
	}

	lookupPRHead = func(*wt.Worktree) (string, error) { return "", errors.New("GitHub is down") }
	if err := runReviewClose(nil, []string{"5"}); err == nil ||
		!strings.Contains(err.Error(), "GitHub is down") || !strings.Contains(err.Error(), "nothing was closed") {
		t.Errorf("runReviewClose with no PR head = %v, want it to refuse", err)
	}
	if !exists(path) {
		t.Fatal("the worktree was removed without the PR head")
	}

	// A commit only the review branch holds is lost by the next zen review.
	if err := os.WriteFile(filepath.Join(path, "fix"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	closeGit(t, path, "add", "fix")
	closeGit(t, path, "commit", "-q", "-m", "reviewer fix")
	lookupPRHead = func(m *wt.Worktree) (string, error) {
		if m.PRNumber != 5 {
			t.Errorf("lookupPRHead got PR %d, want 5", m.PRNumber)
		}
		return head, nil
	}
	err := runReviewClose(nil, []string{"5"})
	if !errors.Is(err, wt.ErrWorktreeLocalCommits) || !strings.Contains(err.Error(), "zen review 5") {
		t.Errorf("runReviewClose with a local commit = %v, want ErrWorktreeLocalCommits and the zen review hint", err)
	}
	if !exists(path) {
		t.Fatal("a review worktree with a local commit was removed")
	}

	lookupPRHead = func(*wt.Worktree) (string, error) { return closeGit(t, path, "rev-parse", "HEAD"), nil }
	if err := runReviewClose(nil, []string{"5"}); err != nil {
		t.Fatalf("runReviewClose at the PR head = %v", err)
	}
	if exists(path) {
		t.Error("the review worktree is still there after close")
	}
}

func TestRunReviewCloseAtCwdWantsAReview(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	t.Chdir(path)
	if err := runReviewClose(nil, nil); err == nil || !strings.Contains(err.Error(), "not a PR review worktree") {
		t.Errorf("runReviewClose() in a feature worktree = %v", err)
	}
}

func TestCheckRemovableAndRemoveWorktreeFeature(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	plan := closePlan{name: "app-feature", path: path, origin: e.origin}
	if err := checkRemovable(plan); err != nil {
		t.Fatalf("checkRemovable() = %v", err)
	}
	if err := removeWorktree(plan); err != nil {
		t.Fatalf("removeWorktree() = %v", err)
	}
	if exists(path) {
		t.Error("removeWorktree left the worktree")
	}
}

func TestFindWorktreeExact(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	for _, target := range []string{"app-feature", path} {
		m, err := findWorktreeExact(target)
		if err != nil || m.Name != "app-feature" {
			t.Errorf("findWorktreeExact(%q) = %+v, %v", target, m, err)
		}
	}
	t.Chdir(e.root)
	if m, err := findWorktreeExact("app-feature"); err != nil || m.Path == "" {
		t.Errorf("findWorktreeExact by name from elsewhere = %+v, %v", m, err)
	}
	if m, err := findWorktreeExact("./app-feature"); err != nil {
		t.Errorf("findWorktreeExact(relative path) = %+v, %v", m, err)
	}
	if _, err := findWorktreeExact("nope"); err == nil || !strings.Contains(err.Error(), `no worktree found matching "nope"`) {
		t.Errorf("findWorktreeExact(nope) = %v", err)
	}
}

// fakeTmux puts a tmux stand-in first on PATH and returns its call log. It
// prints $FAKE_TMUX_OUT, and fails with $FAKE_TMUX_ERR for a call whose
// arguments contain $FAKE_TMUX_FAIL_ON.
func fakeTmux(t *testing.T) (log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_TMUX_LOG"
if [ -n "$FAKE_TMUX_FAIL_ON" ]; then
	case "$*" in *"$FAKE_TMUX_FAIL_ON"*) printf '%s' "$FAKE_TMUX_ERR" >&2; exit 1;; esac
fi
printf '%s' "$FAKE_TMUX_OUT"
`
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_TMUX_LOG", log)
	t.Setenv("FAKE_TMUX_OUT", "")
	t.Setenv("FAKE_TMUX_ERR", "")
	t.Setenv("FAKE_TMUX_FAIL_ON", "")
	t.Setenv("TMUX", "/tmp/fake,1,0")
	return log
}

func fakeCalls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func paneOf(window, path string) string {
	return strings.Join([]string{window, "$0", path, path, "4242"}, "\x1f") + "\n"
}

func TestFinishCloseKillsItsWindows(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	log := fakeTmux(t)
	t.Setenv("FAKE_TMUX_OUT", paneOf("@3", path))
	plan := closePlan{name: "app-feature", path: path, origin: e.origin, cleanSessions: true}

	// A session file for the worktree goes with it.
	proj := session.ProjectDirPath(path)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	// The ID is random: pgrep -f matches it against every command line.
	sess := filepath.Join(proj, fmt.Sprintf("zen-test-%d-%d.jsonl", os.Getpid(), time.Now().UnixNano()))
	if err := os.WriteFile(sess, []byte(`{"type":"user","cwd":"`+path+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := finishClose(defaultCloseOps, plan); err != nil {
		t.Fatalf("finishClose() = %v", err)
	}
	if exists(path) {
		t.Error("the worktree is still there")
	}
	if exists(sess) {
		t.Error("the agent's session file is still there")
	}
	var killed bool
	for _, c := range fakeCalls(t, log) {
		killed = killed || c == "kill-window -t @3"
	}
	if !killed {
		t.Errorf("tmux calls = %q, want kill-window -t @3", fakeCalls(t, log))
	}
}

func TestFinishCloseKeepsTheWorktreeWhenAWindowWontClose(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	fakeTmux(t)
	t.Setenv("FAKE_TMUX_OUT", paneOf("@3", path))
	t.Setenv("FAKE_TMUX_FAIL_ON", "kill-window")
	t.Setenv("FAKE_TMUX_ERR", "server busy")

	err := finishClose(defaultCloseOps, closePlan{name: "app-feature", path: path, origin: e.origin})
	if err == nil || !strings.Contains(err.Error(), "closed 0 of 1 tmux windows") || !strings.Contains(err.Error(), "server busy") {
		t.Errorf("finishClose() = %v, want the failed kill reported", err)
	}
	if !exists(path) {
		t.Error("the worktree was removed although its window stayed open")
	}
}

func TestFinishCloseWithNoWindow(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	if err := finishClose(defaultCloseOps, closePlan{name: "app-feature", path: path, origin: e.origin}); err != nil {
		t.Fatalf("finishClose() outside tmux = %v", err)
	}
	if exists(path) {
		t.Error("the worktree is still there")
	}
	// Refusals from the recheck come back unchanged.
	if err := finishClose(defaultCloseOps, closePlan{name: "main", path: e.origin, origin: e.origin}); err == nil ||
		!strings.Contains(err.Error(), "main checkout") {
		t.Errorf("finishClose(main checkout) = %v", err)
	}
}

func TestRunCloseFinish(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	t.Cleanup(func() {
		finishPath, finishOrigin, finishName, finishClient, finishCleanSessions = "", "", "", "", false
		finishPR, finishPRHead = 0, ""
	})

	if err := runCloseFinish(nil, nil); err == nil || !strings.Contains(err.Error(), "--path and --origin are required") {
		t.Errorf("runCloseFinish() with no flags = %v", err)
	}

	log := fakeTmux(t)
	t.Setenv("TMUX", "")
	finishPath, finishOrigin, finishName, finishClient = e.origin, e.origin, "main", "/dev/pts/9"
	if err := runCloseFinish(nil, nil); err == nil {
		t.Error("runCloseFinish(main checkout) = nil, want an error")
	}
	finishPath, finishName = path, "app-feature"
	if err := runCloseFinish(nil, nil); err != nil {
		t.Fatalf("runCloseFinish() = %v", err)
	}
	if exists(path) {
		t.Error("the worktree is still there")
	}
	// The outcome of both runs is shown on the client.
	var shown []string
	for _, c := range fakeCalls(t, log) {
		if strings.HasPrefix(c, "display-message -c /dev/pts/9") {
			shown = append(shown, c)
		}
	}
	if len(shown) != 2 || !strings.Contains(shown[0], "could not close main") || !strings.Contains(shown[1], "closed app-feature") {
		t.Errorf("status messages = %q", shown)
	}
}

func TestSpawnCloseFinish(t *testing.T) {
	e := newCloseEnv(t)
	log := fakeTmux(t)
	plan := closePlan{name: "app-feature", path: filepath.Join(e.root, "app-feature"), origin: e.origin, client: "/dev/pts/9"}

	logPath, err := spawnCloseFinish(plan)
	if err != nil {
		t.Fatal(err)
	}
	if logPath != closeLogPath() {
		t.Errorf("log path = %q, want %q", logPath, closeLogPath())
	}
	calls := fakeCalls(t, log)
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "run-shell -b ") || !strings.Contains(calls[0], "__close-launch") {
		t.Fatalf("tmux calls = %q, want one run-shell of __close-launch", calls)
	}
	jobs, _ := filepath.Glob(filepath.Join(filepath.Dir(logPath), "close-job-*.json"))
	if len(jobs) != 1 {
		t.Fatalf("job files = %v, want one for the launcher", jobs)
	}
	info, err := os.Stat(jobs[0])
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("job file %v mode = %v", jobs[0], info)
	}
	job, err := readJobFile(jobs[0])
	if err != nil {
		t.Fatal(err)
	}
	if job.Dir != e.origin || job.Client != plan.client || len(job.Args) < 2 || job.Args[1] != "__close-finish" {
		t.Errorf("job = %+v", job)
	}

	// With tmux unable to run it, nothing is left behind and the close
	// does not go ahead from here.
	t.Setenv("FAKE_TMUX_FAIL_ON", "run-shell")
	t.Setenv("FAKE_TMUX_ERR", "no server")
	if _, err := spawnCloseFinish(plan); err == nil || !strings.Contains(err.Error(), "nothing was closed") {
		t.Errorf("spawnCloseFinish() with a failing tmux = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(logPath), "close-job-*.json")); len(left) != 0 {
		t.Errorf("a failed launch left job files: %v", left)
	}
}

func TestCloseLaunchCmd(t *testing.T) {
	e := newCloseEnv(t)
	log := fakeTmux(t)
	t.Setenv("FAKE_TMUX_OUT", "")
	logFile := filepath.Join(e.root, "launch.log")
	job := closeJob{
		Args: []string{"/bin/sh", "-c", "echo launched"},
		Env:  []string{"PATH=/usr/bin:/bin"},
		Dir:  e.root, Log: logFile, Client: "/dev/pts/9",
	}
	path, err := writeJobFile(e.root, job)
	if err != nil {
		t.Fatal(err)
	}
	if err := closeLaunchCmd.RunE(closeLaunchCmd, []string{path}); err != nil {
		t.Fatal(err)
	}
	if exists(path) {
		t.Error("the launcher left the job file")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if data, _ := os.ReadFile(logFile); strings.Contains(string(data), "launched") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the launched command did not write to the log")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A command that cannot start is shown on the client, not lost.
	job.Args = []string{filepath.Join(e.root, "no-such-binary")}
	path, err = writeJobFile(e.root, job)
	if err != nil {
		t.Fatal(err)
	}
	if err := closeLaunchCmd.RunE(closeLaunchCmd, []string{path}); err == nil {
		t.Error("the launcher accepted a command that cannot start")
	}
	var shown bool
	for _, c := range fakeCalls(t, log) {
		shown = shown || strings.Contains(c, "could not start the close")
	}
	if !shown {
		t.Errorf("tmux calls = %q, want a message that the close did not start", fakeCalls(t, log))
	}
	if err := closeLaunchCmd.RunE(closeLaunchCmd, []string{filepath.Join(e.root, "missing")}); err == nil {
		t.Error("the launcher accepted a missing job file")
	}
}

func TestCleanAllSessions(t *testing.T) {
	e := newCloseEnv(t)
	path := filepath.Join(e.root, "app-gone")
	proj := session.ProjectDirPath(path)
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	sess := filepath.Join(proj, "s.jsonl")
	if err := os.WriteFile(sess, []byte(`{"type":"user","cwd":"`+path+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanAllSessions(path, path)
	if exists(sess) {
		t.Error("cleanAllSessions left the session file")
	}
	// With nothing to clean it is quiet.
	cleanAllSessions(filepath.Join(e.root, "other"), filepath.Join(e.root, "other"))
}

func TestWaitForAgentsToExit(t *testing.T) {
	e := newCloseEnv(t)
	path := e.addWorktree(t, "app-feature", "feature")
	if !waitForAgentsToExit(path, time.Second) {
		t.Error("waitForAgentsToExit() = false with no agent running")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the stand-in agent needs /proc")
	}
	// The kernel names a script's process after the script, so a script
	// called claude looks like the agent.
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Dir = path
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot run the stand-in agent: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if waitForAgentsToExit(path, 400*time.Millisecond) {
		t.Error("waitForAgentsToExit() = true with an agent still running")
	}
}

func TestCloseLogPath(t *testing.T) {
	t.Setenv("ZEN_HOME", "/z")
	if got := closeLogPath(); got != "/z/close.log" {
		t.Errorf("closeLogPath() = %q", got)
	}
}
