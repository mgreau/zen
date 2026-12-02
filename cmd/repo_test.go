package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/gitrepo"
)

// repoTestHome points HOME at a fresh directory holding a zen config with one
// repo, and returns the home directory and the config file's path.
func repoTestHome(t *testing.T) (home, cfgPath string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("ZEN_HOME", "")
	cfgPath = filepath.Join(home, ".zen", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("repos:\n  mono:\n    full_name: chainguard-dev/mono\n    base_path: ~/git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return home, cfgPath
}

// cloneWithOrigin creates a git repo at dir whose origin is url.
func cloneWithOrigin(t *testing.T, dir, url string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func readConfig(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRunRepoAdd(t *testing.T) {
	home, cfgPath := repoTestHome(t)
	clone := filepath.Join(home, "src", "zen")
	cloneWithOrigin(t, clone, "git@github.com:mgreau/zen.git")

	if err := runRepoAdd(repoAddCmd, []string{clone}); err != nil {
		t.Fatalf("runRepoAdd: %v", err)
	}
	got := readConfig(t, cfgPath)
	if !strings.Contains(got, "full_name: mgreau/zen") || !strings.Contains(got, "base_path: ~/src") {
		t.Fatalf("config after runRepoAdd is missing the zen entry:\n%s", got)
	}

	// Adding the same clone again leaves the file as it is.
	if err := runRepoAdd(repoAddCmd, []string{clone}); err != nil {
		t.Fatalf("runRepoAdd again: %v", err)
	}
	if again := readConfig(t, cfgPath); again != got {
		t.Errorf("re-adding changed the config:\n%s", again)
	}
}

func TestRunRepoAddDefaultsToCurrentDir(t *testing.T) {
	home, cfgPath := repoTestHome(t)
	clone := filepath.Join(home, "src", "zen")
	cloneWithOrigin(t, clone, "https://github.com/mgreau/zen.git")
	t.Chdir(clone)

	if err := runRepoAdd(repoAddCmd, nil); err != nil {
		t.Fatalf("runRepoAdd: %v", err)
	}
	if got := readConfig(t, cfgPath); !strings.Contains(got, "full_name: mgreau/zen") {
		t.Errorf("config after runRepoAdd in the clone is missing the zen entry:\n%s", got)
	}
}

func TestRunRepoAddErrors(t *testing.T) {
	t.Run("not a git repo", func(t *testing.T) {
		home, _ := repoTestHome(t)
		if err := runRepoAdd(repoAddCmd, []string{home}); err == nil {
			t.Error("runRepoAdd outside a git repo should fail")
		}
	})

	t.Run("short name taken by another repo", func(t *testing.T) {
		home, cfgPath := repoTestHome(t)
		clone := filepath.Join(home, "src", "mono")
		cloneWithOrigin(t, clone, "git@github.com:someone/mono.git")
		before := readConfig(t, cfgPath)
		if err := runRepoAdd(repoAddCmd, []string{clone}); err == nil {
			t.Error("runRepoAdd should refuse a short name another repo already uses")
		}
		if after := readConfig(t, cfgPath); after != before {
			t.Errorf("a refused add changed the config:\n%s", after)
		}
	})
}

// stubRegistrationPrompt makes offerRegisterRepo see the given terminal state
// and answer, and resets cfg to a config with no repos.
func stubRegistrationPrompt(t *testing.T, interactive, answer bool) *bool {
	t.Helper()
	origCfg, origInteractive, origConfirm := cfg, promptInteractive, confirmRegistration
	t.Cleanup(func() { cfg, promptInteractive, confirmRegistration = origCfg, origInteractive, origConfirm })

	asked := false
	cfg = &config.Config{Repos: map[string]config.RepoConfig{}}
	promptInteractive = func() bool { return interactive }
	confirmRegistration = func(string) bool { asked = true; return answer }
	return &asked
}

func TestOfferRegisterRepo(t *testing.T) {
	info := func(home string) gitrepo.Info {
		return gitrepo.Info{Short: "zen", FullName: "mgreau/zen", BasePath: filepath.Join(home, "src")}
	}

	t.Run("accepted", func(t *testing.T) {
		home, cfgPath := repoTestHome(t)
		stubRegistrationPrompt(t, true, true)
		if !offerRegisterRepo(info(home)) {
			t.Fatal("offerRegisterRepo should register when the user accepts")
		}
		if got := cfg.Repos["zen"].FullName; got != "mgreau/zen" {
			t.Errorf("in-memory cfg not updated: Repos[zen].FullName = %q", got)
		}
		if got := readConfig(t, cfgPath); !strings.Contains(got, "full_name: mgreau/zen") {
			t.Errorf("config file not updated:\n%s", got)
		}
	})

	t.Run("declined", func(t *testing.T) {
		home, cfgPath := repoTestHome(t)
		stubRegistrationPrompt(t, true, false)
		before := readConfig(t, cfgPath)
		if offerRegisterRepo(info(home)) {
			t.Error("offerRegisterRepo registered after the user declined")
		}
		if after := readConfig(t, cfgPath); after != before {
			t.Errorf("a declined offer changed the config:\n%s", after)
		}
	})

	t.Run("not interactive", func(t *testing.T) {
		home, _ := repoTestHome(t)
		asked := stubRegistrationPrompt(t, false, true)
		if offerRegisterRepo(info(home)) || *asked {
			t.Error("offerRegisterRepo must not prompt without a terminal")
		}
	})

	t.Run("already registered", func(t *testing.T) {
		home, _ := repoTestHome(t)
		asked := stubRegistrationPrompt(t, true, true)
		cfg.Repos["zen-fork"] = config.RepoConfig{FullName: "mgreau/zen"}
		if offerRegisterRepo(info(home)) || *asked {
			t.Error("offerRegisterRepo should not offer a repo that is already registered")
		}
	})

	t.Run("write fails", func(t *testing.T) {
		home, cfgPath := repoTestHome(t)
		if err := os.Remove(cfgPath); err != nil {
			t.Fatal(err)
		}
		stubRegistrationPrompt(t, true, true)
		if offerRegisterRepo(info(home)) {
			t.Error("offerRegisterRepo reported success with no config file to write")
		}
		if _, ok := cfg.Repos["zen"]; ok {
			t.Error("in-memory cfg updated although the config file was not")
		}
	})
}
