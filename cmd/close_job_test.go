package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mgreau/zen/internal/agent"
	wt "github.com/mgreau/zen/internal/worktree"
)

func TestCloseJobEnv(t *testing.T) {
	environ := []string{
		"HOME=/home/u", "PATH=/usr/bin", "ZEN_HOME=/z", "TMUX=/tmp/tmux-1/default,1,0",
		"LANG=C.UTF-8", "LC_ALL=C", "XDG_RUNTIME_DIR=/run/user/1", "CODEX_HOME=/c",
		"CLAUDE_CONFIG_DIR=/cc", "SHELL=/bin/sh", "USER=u",
		"GITHUB_TOKEN=ghp_secret", "ANTHROPIC_API_KEY=sk-secret", "AWS_SECRET_ACCESS_KEY=x",
		"LCX=notlocale", "NOEQUALS",
	}
	got := closeJobEnv(environ)
	want := environ[:11]
	if !slices.Equal(got, want) {
		t.Errorf("closeJobEnv() =\n  %q\nwant\n  %q", got, want)
	}
}

func TestJobFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	job := closeJob{
		Args:   []string{"/bin/zen", "__close-finish", "--path", "/w/a #b"},
		Env:    closeJobEnv([]string{"HOME=/h", "GITHUB_TOKEN=ghp_secret"}),
		Dir:    "/w/origin",
		Log:    filepath.Join(dir, "close.log"),
		Client: "/dev/pts/3",
	}
	path, err := writeJobFile(dir, job)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("job file mode = %v, want 0600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "ghp_secret") {
		t.Errorf("job file holds a secret: %s", data)
	}

	got, err := readJobFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Args, job.Args) || !slices.Equal(got.Env, job.Env) ||
		got.Dir != job.Dir || got.Log != job.Log || got.Client != job.Client {
		t.Errorf("round trip = %+v, want %+v", got, job)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("job file still exists after it was read: %v", err)
	}
}

func TestReadJobFileRejects(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, body := range map[string]string{
		"garbage": "not json",
		"no-args": `{"log":"/l"}`,
		"no-log":  `{"args":["/bin/zen"]}`,
	} {
		p := write(name, body)
		if _, err := readJobFile(p); err == nil {
			t.Errorf("%s: readJobFile accepted it", name)
		}
	}
	if _, err := readJobFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("readJobFile accepted a missing file")
	}
}

func TestRemoveStaleJobs(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "close-job-old.json")
	fresh := filepath.Join(dir, "close-job-fresh.json")
	other := filepath.Join(dir, "close.log")
	for _, p := range []string{old, fresh, other} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * staleJobAge)
	for _, p := range []string{old, other} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	removeStaleJobs(dir)
	for p, wantGone := range map[string]bool{old: true, fresh: false, other: false} {
		if _, err := os.Stat(p); os.IsNotExist(err) != wantGone {
			t.Errorf("%s gone = %v, want %v", filepath.Base(p), os.IsNotExist(err), wantGone)
		}
	}
}

// TestStartDetachedUsesJobEnv checks the launcher starts the command with
// exactly the job's environment and directory, logging to the job's log.
func TestStartDetachedUsesJobEnv(t *testing.T) {
	t.Setenv("ZEN_TEST_LEAK", "from-the-launcher")
	dir := t.TempDir()
	work := t.TempDir()
	logPath := filepath.Join(dir, "sub-close.log")
	job := closeJob{
		Args: []string{"/bin/sh", "-c", `echo "var=$ZEN_TEST_VAR leak=$ZEN_TEST_LEAK pwd=$(pwd -P)"`},
		Env:  []string{"ZEN_TEST_VAR=hello", "PATH=/usr/bin:/bin"},
		Dir:  work,
		Log:  logPath,
	}
	if err := startDetached(job); err != nil {
		t.Fatal(err)
	}
	realWork, _ := filepath.EvalSymlinks(work)
	want := "var=hello leak= pwd=" + realWork
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, _ := os.ReadFile(logPath)
		if strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log = %q, want a line with %q", data, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStartDetachedFailsOnMissingCommand(t *testing.T) {
	err := startDetached(closeJob{
		Args: []string{filepath.Join(t.TempDir(), "no-such-zen")},
		Dir:  t.TempDir(),
		Log:  filepath.Join(t.TempDir(), "close.log"),
	})
	if err == nil {
		t.Fatal("startDetached succeeded for a missing command")
	}
}

type fakeStop struct {
	exitedAfter int // exited calls that return false before one returns true; -1 never
	calls       int
	procs       []agent.Proc
	sessions    []int
	terminated  []int
}

func (f *fakeStop) ops() stopOps {
	return stopOps{
		exited: func(string, time.Duration) bool {
			f.calls++
			return f.exitedAfter >= 0 && f.calls > f.exitedAfter
		},
		procs:       func() []agent.Proc { return f.procs },
		sessionPIDs: func(string) []int { return f.sessions },
		terminate:   func(pid int) { f.terminated = append(f.terminated, pid) },
	}
}

func TestStopAgents(t *testing.T) {
	wtPath := t.TempDir()
	elsewhere := t.TempDir()
	inWT := func(pid int) agent.Proc { return agent.Proc{PID: pid, Cwd: filepath.Join(wtPath, "sub")} }

	tests := []struct {
		name          string
		fake          fakeStop
		pids          []int
		wantErr       bool
		wantTerminate []int
		wantCalls     int
	}{
		{name: "agents exit on hangup", fake: fakeStop{exitedAfter: 0}, pids: []int{10}, wantCalls: 1},
		{
			name:          "agent in the worktree gets SIGTERM",
			fake:          fakeStop{exitedAfter: 1, procs: []agent.Proc{inWT(10)}},
			pids:          []int{10},
			wantTerminate: []int{10},
			wantCalls:     2,
		},
		{
			name:          "session process gets SIGTERM",
			fake:          fakeStop{exitedAfter: 1, sessions: []int{11}},
			pids:          []int{11},
			wantTerminate: []int{11},
			wantCalls:     2,
		},
		{
			name:      "reused pid, now elsewhere, is left alone",
			fake:      fakeStop{exitedAfter: 1, procs: []agent.Proc{{PID: 10, Cwd: elsewhere}}},
			pids:      []int{10},
			wantCalls: 2,
		},
		{
			name:      "pid that is gone is left alone",
			fake:      fakeStop{exitedAfter: 1},
			pids:      []int{10},
			wantCalls: 2,
		},
		{
			name:          "live process not among the stopping pids is left alone",
			fake:          fakeStop{exitedAfter: 1, procs: []agent.Proc{inWT(10), inWT(20)}},
			pids:          []int{10},
			wantTerminate: []int{10},
			wantCalls:     2,
		},
		{
			name:          "agent that ignores SIGTERM fails",
			fake:          fakeStop{exitedAfter: -1, procs: []agent.Proc{inWT(10)}},
			pids:          []int{10},
			wantErr:       true,
			wantTerminate: []int{10},
			wantCalls:     2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.fake
			err := stopAgents(f.ops(), wtPath, tt.pids)
			if tt.wantErr {
				if !errors.Is(err, wt.ErrWorktreeActive) {
					t.Fatalf("stopAgents() error = %v, want ErrWorktreeActive", err)
				}
			} else if err != nil {
				t.Fatalf("stopAgents() error = %v", err)
			}
			if !slices.Equal(f.terminated, tt.wantTerminate) {
				t.Errorf("terminated = %v, want %v", f.terminated, tt.wantTerminate)
			}
			if f.calls != tt.wantCalls {
				t.Errorf("waited %d times, want %d", f.calls, tt.wantCalls)
			}
		})
	}
}
