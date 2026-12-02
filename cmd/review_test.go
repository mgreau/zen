package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/review"
	"github.com/mgreau/zen/internal/worktree"
)

// pipeStdin replaces os.Stdin with the read end of a pipe holding input, the
// shape `yes | zen review 20` produces. Returns the reader so a test can check
// what is left unread.
func pipeStdin(t *testing.T, input string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, input); err != nil {
		t.Fatal(err)
	}
	w.Close()

	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
	})
	return r
}

func TestConfirmResetWorktree_pipedYesIsDeclined(t *testing.T) {
	// Regression: `yes | zen review 20 --no-terminal` ran git reset --hard.
	// fmt.Scanln happily read the pipe; only --json was checked. A confirmation
	// that discards commits has to come from a terminal.
	r := pipeStdin(t, "y\ny\ny\n")
	oldJSON := jsonFlag
	jsonFlag = false
	t.Cleanup(func() { jsonFlag = oldJSON })

	if confirmResetWorktree(review.ResetRequest{PRNumber: 20, UniqueCommits: 2}) {
		t.Fatal("piped stdin confirmed a hard reset")
	}

	// The prompt must not have consumed the pipe either: nothing was asked.
	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(rest) != "y\ny\ny\n" {
		t.Fatalf("piped input was consumed by a prompt: %q left", rest)
	}
}

func TestConfirmResetWorktree_jsonNeverResets(t *testing.T) {
	pipeStdin(t, "y\n")
	oldJSON := jsonFlag
	jsonFlag = true
	t.Cleanup(func() { jsonFlag = oldJSON })

	if confirmResetWorktree(review.ResetRequest{PRNumber: 20}) {
		t.Fatal("--json confirmed a hard reset")
	}
}

func TestConfirmResetWorktree_bothResetKindsDecline(t *testing.T) {
	pipeStdin(t, "yes\n")
	oldJSON := jsonFlag
	jsonFlag = false
	t.Cleanup(func() { jsonFlag = oldJSON })

	for _, kind := range []review.ResetKind{review.ResetDiverged, review.ResetBehind} {
		if confirmResetWorktree(review.ResetRequest{PRNumber: 20, Kind: kind, UniqueCommits: 1}) {
			t.Fatalf("piped stdin confirmed a %s reset", kind)
		}
	}
}

func TestReviewDirections(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"12"}, ""},
		{[]string{"12", "  no public IPs \n"}, "no public IPs"},
		{[]string{"12", "   "}, ""},
	} {
		if got := reviewDirections(tc.args); got != tc.want {
			t.Errorf("reviewDirections(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

// captureStd runs fn with os.Stdout and os.Stderr redirected to temp files and
// returns what each received.
func captureStd(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	errf, err := os.Create(filepath.Join(dir, "err"))
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, errf
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	fn()
	out.Close()
	errf.Close()
	o, _ := os.ReadFile(out.Name())
	e, _ := os.ReadFile(errf.Name())
	return string(o), string(e)
}

func TestWarnDirectionsUnsent(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		directions              string
		jsonPrinted, noTerminal bool
		want                    bool
	}{
		{"no directions", "", true, true, false},
		// A failed refresh with --json prints no result and opens the session,
		// which delivers the directions; warning there made users paste twice.
		{"json refresh failed, session opens", "x", false, false, false},
		{"json printed", "x", true, false, true},
		{"no-terminal", "x", false, true, true},
	} {
		var got bool
		_, stderr := captureStd(t, func() {
			got = warnDirectionsUnsent(tc.directions, tc.jsonPrinted, tc.noTerminal)
		})
		if got != tc.want {
			t.Errorf("%s: warned = %v, want %v", tc.name, got, tc.want)
		}
		if got != strings.Contains(stderr, "Directions not sent") {
			t.Errorf("%s: stderr = %q", tc.name, stderr)
		}
		if got && !strings.Contains(stderr, agent.DirectionsPrompt(tc.directions)) {
			t.Errorf("%s: stderr lacks the text to paste: %q", tc.name, stderr)
		}
	}
}

func TestPrintDirections(t *testing.T) {
	out, _ := captureStd(t, func() { printDirections("") })
	if out != "" {
		t.Errorf("empty directions printed %q", out)
	}
	out, _ = captureStd(t, func() { printDirections("no public IPs") })
	if !strings.Contains(out, "Directions:") || !strings.Contains(out, "no public IPs") {
		t.Errorf("printDirections output = %q", out)
	}
}

func TestRunReviewArgs(t *testing.T) {
	// No PR number: print help and succeed.
	var err error
	captureStd(t, func() { err = runReview(reviewCmd, nil) })
	if err != nil {
		t.Errorf("runReview(no args) = %v, want nil", err)
	}
	// Directions follow the PR number; a bad number is rejected before any
	// GitHub or config access.
	captureStd(t, func() { err = runReview(reviewCmd, []string{"abc", "no public IPs"}) })
	if err == nil || !strings.Contains(err.Error(), "invalid PR number") {
		t.Errorf("runReview(bad PR number) = %v, want invalid PR number", err)
	}
}

func TestOpenNewSessionPassesDirections(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // ensureReviewPrompt installs under $HOME
	oldNo, oldDir := resumeNoITerm, resumeDirections
	resumeNoITerm, resumeDirections = true, "no public IPs"
	t.Cleanup(func() { resumeNoITerm, resumeDirections = oldNo, oldDir })

	w := worktree.Worktree{Path: t.TempDir(), Name: "pr-1", Type: worktree.TypePRReview}
	var err error
	out, _ := captureStd(t, func() {
		err = openNewSession(w, nil, agent.New(agent.Claude, "claude"), nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no public IPs") {
		t.Errorf("start command lacks the directions:\n%s", out)
	}
}
