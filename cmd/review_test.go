package cmd

import (
	"context"
	"io"
	"os"
	"testing"

	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/gitrepo"
	"github.com/mgreau/zen/internal/review"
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

func TestShouldOfferRegistrationForPR(t *testing.T) {
	oldCfg, oldInteractive, oldPRInRepo := cfg, promptInteractive, prInRepo
	t.Cleanup(func() { cfg, promptInteractive, prInRepo = oldCfg, oldInteractive, oldPRInRepo })

	cfg = &config.Config{Repos: map[string]config.RepoConfig{
		"mono": {FullName: "example/mono", BasePath: "/src"},
	}}
	unregistered := gitrepo.Info{Short: "zen", FullName: "mgreau/zen", BasePath: "/src"}
	registered := gitrepo.Info{Short: "mono", FullName: "example/mono", BasePath: "/src"}

	tests := []struct {
		name        string
		info        gitrepo.Info
		interactive bool
		prExists    bool
		want        bool
		wantLookup  bool
	}{
		{"PR is in the clone's repo", unregistered, true, true, true, true},
		{"PR is not in the clone's repo", unregistered, true, false, false, true},
		{"clone already registered", registered, true, true, false, false},
		{"not interactive", unregistered, false, true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			promptInteractive = func() bool { return tt.interactive }
			looked := false
			prInRepo = func(_ context.Context, fullName string, n int) bool {
				looked = true
				if fullName != tt.info.FullName || n != 42 {
					t.Errorf("looked up %s#%d, want %s#42", fullName, n, tt.info.FullName)
				}
				return tt.prExists
			}
			if got := shouldOfferRegistrationForPR(context.Background(), tt.info, 42); got != tt.want {
				t.Errorf("shouldOfferRegistrationForPR = %v, want %v", got, tt.want)
			}
			if looked != tt.wantLookup {
				t.Errorf("GitHub lookup made = %v, want %v", looked, tt.wantLookup)
			}
		})
	}
}
