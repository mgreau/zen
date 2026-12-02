package tmux

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTmux puts a tmux stand-in first on PATH, so these tests need no tmux
// binary or server. It appends each call's arguments to the returned log
// file, prints $FAKE_TMUX_OUT, and exits 1, after printing $FAKE_TMUX_ERR,
// for a call whose arguments contain $FAKE_TMUX_FAIL_ON. With that unset it
// fails every call when $FAKE_TMUX_EXIT is 1.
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
elif [ "$FAKE_TMUX_EXIT" = 1 ]; then
	printf '%s' "$FAKE_TMUX_ERR" >&2
	exit 1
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
	t.Setenv("FAKE_TMUX_EXIT", "")
	t.Setenv("FAKE_TMUX_FAIL_ON", "")
	t.Setenv("TMUX", "/tmp/fake,1,0")
	t.Setenv("TMUX_PANE", "%1")
	return log
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func TestRunning(t *testing.T) {
	t.Setenv("TMUX", "")
	if Running() {
		t.Error("Running() = true without $TMUX")
	}
	t.Setenv("TMUX", "/tmp/s,1,0")
	if !Running() {
		t.Error("Running() = false with $TMUX")
	}
}

func TestWindowsForFake(t *testing.T) {
	log := fakeTmux(t)
	wtPath := canonical(t.TempDir())

	t.Setenv("TMUX", "")
	if _, err := WindowsFor(wtPath); err != ErrNotInTmux {
		t.Errorf("WindowsFor outside tmux = %v, want ErrNotInTmux", err)
	}
	t.Setenv("TMUX", "/tmp/fake,1,0")

	t.Setenv("FAKE_TMUX_OUT", paneLine("@7", "$1", wtPath, wtPath, "55")+"\n")
	wins, err := WindowsFor(wtPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(wins) != 1 || wins[0].ID != "@7" || len(wins[0].PanePIDs) != 1 || wins[0].PanePIDs[0] != 55 {
		t.Errorf("WindowsFor() = %+v, want window @7 with pane 55", wins)
	}
	got := calls(t, log)
	if len(got) != 1 || !strings.HasPrefix(got[0], "list-panes -a -F ") || !strings.Contains(got[0], WorktreeOption) {
		t.Errorf("tmux calls = %q, want one list-panes naming %s", got, WorktreeOption)
	}

	t.Setenv("FAKE_TMUX_EXIT", "1")
	if _, err := WindowsFor(wtPath); err == nil || !strings.Contains(err.Error(), "list-panes") {
		t.Errorf("WindowsFor with a failing tmux = %v, want a list-panes error", err)
	}
}

func TestCurrentWindowAndClientName(t *testing.T) {
	log := fakeTmux(t)
	t.Setenv("FAKE_TMUX_OUT", "@5\n")
	if got := CurrentWindow(); got != "@5" {
		t.Errorf("CurrentWindow() = %q, want @5", got)
	}
	if got := ClientName(); got != "@5" {
		t.Errorf("ClientName() = %q, want the trimmed output", got)
	}
	got := calls(t, log)
	if len(got) != 2 || got[0] != "display-message -p -t %1 #{window_id}" || got[1] != "display-message -p -t %1 #{client_name}" {
		t.Errorf("tmux calls = %q", got)
	}

	t.Setenv("FAKE_TMUX_EXIT", "1")
	if got := CurrentWindow(); got != "" {
		t.Errorf("CurrentWindow() with a failing tmux = %q, want empty", got)
	}
	if got := ClientName(); got != "" {
		t.Errorf("ClientName() with a failing tmux = %q, want empty", got)
	}

	// Without a pane, tmux would guess one: report nothing and ask nothing.
	t.Setenv("TMUX_PANE", "")
	before := len(calls(t, log))
	if CurrentWindow() != "" || ClientName() != "" {
		t.Error("CurrentWindow or ClientName answered without $TMUX_PANE")
	}
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("TMUX", "")
	if CurrentWindow() != "" || ClientName() != "" {
		t.Error("CurrentWindow or ClientName answered outside tmux")
	}
	if after := len(calls(t, log)); after != before {
		t.Errorf("tmux was called %d more time(s) without a pane or outside tmux", after-before)
	}
}

func TestKillWindowFake(t *testing.T) {
	log := fakeTmux(t)
	if err := KillWindow("@3"); err != nil {
		t.Fatalf("KillWindow() = %v", err)
	}
	if got := calls(t, log); len(got) != 1 || got[0] != "kill-window -t @3" {
		t.Errorf("tmux calls = %q", got)
	}

	t.Setenv("FAKE_TMUX_EXIT", "1")
	t.Setenv("FAKE_TMUX_ERR", "can't find window: @3")
	if err := KillWindow("@3"); err != nil {
		t.Errorf("KillWindow of a gone window = %v, want nil", err)
	}
	t.Setenv("FAKE_TMUX_ERR", "server exited unexpectedly")
	err := KillWindow("@3")
	if err == nil || !strings.Contains(err.Error(), "server exited unexpectedly") || !strings.Contains(err.Error(), "@3") {
		t.Errorf("KillWindow() = %v, want an error naming the window and tmux's message", err)
	}
}

func TestRunBackgroundFake(t *testing.T) {
	log := fakeTmux(t)
	if err := RunBackground([]string{"/bin/zen", "it's #1"}, "/tmp/a log"); err != nil {
		t.Fatal(err)
	}
	want := `run-shell -b '/bin/zen' 'it'\''s ##1' >>'/tmp/a log' 2>&1`
	if got := calls(t, log); len(got) != 1 || got[0] != want {
		t.Errorf("tmux calls = %q, want %q", got, want)
	}

	t.Setenv("FAKE_TMUX_EXIT", "1")
	t.Setenv("FAKE_TMUX_ERR", "no server running")
	err := RunBackground([]string{"x"}, "/tmp/log")
	if err == nil || !strings.Contains(err.Error(), "no server running") {
		t.Errorf("RunBackground() = %v, want tmux's message", err)
	}
}

func TestShowMessage(t *testing.T) {
	log := fakeTmux(t)
	ShowMessage("", "nobody to tell")
	if got := calls(t, log); got != nil {
		t.Errorf("ShowMessage without a client called tmux: %q", got)
	}

	ShowMessage("/dev/pts/3", "closed #1")
	got := calls(t, log)
	if len(got) != 1 || got[0] != "display-message -c /dev/pts/3 -d 8000 closed ##1" {
		t.Errorf("tmux calls = %q, want one call with -d and the '#' doubled", got)
	}

	// Older tmux has no -d: fall back to the default display time.
	t.Setenv("FAKE_TMUX_FAIL_ON", "-d 8000")
	ShowMessage("/dev/pts/3", "closed")
	got = calls(t, log)
	if len(got) != 3 || got[2] != "display-message -c /dev/pts/3 closed" {
		t.Errorf("tmux calls = %q, want a retry without -d", got)
	}
}
