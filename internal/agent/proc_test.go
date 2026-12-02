package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mgreau/zen/internal/session"
)

// fakeBin puts executables with the given shell bodies first on PATH.
func fakeBin(t *testing.T, scripts map[string]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestStatParentPID(t *testing.T) {
	tests := []struct {
		name, stat string
		want       int
	}{
		{"plain", "123 (zen) S 45 123 123 0 -1", 45},
		{"name with spaces and parens", "123 (a (b) c) S 77 1", 77},
		{"no closing paren", "123 zen S 45", 0},
		{"too short", "123 (zen) S", 0},
		{"not a number", "123 (zen) S x 1", 0},
		{"empty", "", 0},
	}
	for _, tt := range tests {
		if got := statParentPID(tt.stat); got != tt.want {
			t.Errorf("%s: statParentPID(%q) = %d, want %d", tt.name, tt.stat, got, tt.want)
		}
	}
}

func TestProcParentPIDMissing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	if got := procParentPID(1 << 30); got != 0 {
		t.Errorf("procParentPID(missing) = %d, want 0", got)
	}
}

func TestPsParentPID(t *testing.T) {
	fakeBin(t, map[string]string{"ps": `echo "  4242 "`})
	if got := psParentPID(7); got != 4242 {
		t.Errorf("psParentPID() = %d, want 4242", got)
	}
	fakeBin(t, map[string]string{"ps": `exit 1`})
	if got := psParentPID(7); got != 0 {
		t.Errorf("psParentPID() with a failing ps = %d, want 0", got)
	}
}

func TestProcCommArgs(t *testing.T) {
	fakeBin(t, map[string]string{"ps": `case "$*" in *comm=*) echo " claude ";; *) echo "claude --resume x ";; esac`})
	comm, args := procCommArgs(9)
	if comm != "claude" || args != "claude --resume x" {
		t.Errorf("procCommArgs() = %q, %q", comm, args)
	}
}

func TestListAgentCwdsLsof(t *testing.T) {
	fakeBin(t, map[string]string{
		"lsof": `printf 'p101\nn/work/a\np102\nn/work/b\np103\nn/work/c\n'`,
		"ps": `case "$2" in
101) case "$*" in *comm=*) echo claude;; *) echo "claude --x";; esac;;
102) case "$*" in *comm=*) echo zsh;; *) echo "zsh -l";; esac;;
esac`,
	})
	got := listAgentCwdsLsof()
	if len(got) != 1 || got[0].pid != 101 || got[0].cwd != "/work/a" {
		t.Errorf("listAgentCwdsLsof() = %+v, want only the agent, pid 101 in /work/a", got)
	}

	fakeBin(t, map[string]string{"lsof": `exit 1`})
	if got := listAgentCwdsLsof(); got != nil {
		t.Errorf("listAgentCwdsLsof() with nothing found = %+v, want nil", got)
	}
}

func TestParseLsofCwd(t *testing.T) {
	got := parseLsofCwd([]byte("p10\nn/a\npx\nn/ignored\np11\nn/b\nf\n"))
	if len(got) != 2 || got[10] != "/a" || got[11] != "/b" {
		t.Errorf("parseLsofCwd() = %v, want pids 10 and 11 only", got)
	}
}

func TestCwdsOf(t *testing.T) {
	got := cwdsOf([]procCwd{{1, "/a"}, {2, ""}, {3, "/c"}})
	if !slices.Equal(got, []string{"/a", "/c"}) {
		t.Errorf("cwdsOf() = %v", got)
	}
}

// TestProcsSeesAnAgentInItsWorktree starts a stand-in agent, a script named
// claude, and checks the scan finds it in its working directory.
func TestProcsSeesAnAgentInItsWorktree(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("scans /proc")
	}
	// The kernel names a script's process after the script, so a shell
	// script called claude looks like the agent.
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	cmd := exec.Command(bin)
	cmd.Dir = wt
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot run the stand-in agent: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	ResetProcCache()
	t.Cleanup(ResetProcCache)
	var found *Proc
	for _, p := range Procs() {
		if p.PID == cmd.Process.Pid {
			found = &p
		}
	}
	if found == nil {
		t.Fatalf("Procs() did not list the stand-in agent, pid %d", cmd.Process.Pid)
	}
	if !InWorktree(found.Cwd, wt) {
		t.Errorf("agent cwd %q is not in %q", found.Cwd, wt)
	}
	if InWorktree(found.Cwd, filepath.Join(wt, "sub")) || InWorktree(found.Cwd, filepath.Join(wt, "missing", "x")) {
		t.Error("InWorktree() is true for a worktree the agent is not in")
	}
	if !RunningIn(wt) {
		t.Error("RunningIn() = false for a worktree with an agent in it")
	}
	if len(listAgentCwds()) == 0 {
		t.Error("listAgentCwds() is empty with an agent running")
	}

	// A second scan inside the cache window reuses the first.
	if again := Procs(); len(again) == 0 {
		t.Error("Procs() lost the agent between scans")
	}
	ResetProcCache()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for RunningIn(wt) && time.Now().Before(deadline) {
		ResetProcCache()
		time.Sleep(50 * time.Millisecond)
	}
	if RunningIn(wt) {
		t.Error("RunningIn() still true after the agent was killed")
	}
}

func TestSessionPIDs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wt := t.TempDir()
	dir := session.ProjectDirPath(wt)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sess-1.jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	self := os.Getpid()
	// pgrep matches the session ID on a command line; it lists this process
	// (which must be left out), a duplicate, junk, and two others.
	fakeBin(t, map[string]string{"pgrep": `[ "$2" = sess-1 ] && printf '%s\n' 501 ` + strconv.Itoa(self) + ` 501 junk 502`})
	got := SessionPIDs(wt)
	slices.Sort(got)
	if !slices.Equal(got, []int{501, 502}) {
		t.Errorf("SessionPIDs() = %v, want [501 502]", got)
	}

	if got := SessionPIDs(t.TempDir()); len(got) != 0 {
		t.Errorf("SessionPIDs(no sessions) = %v, want none", got)
	}
}
