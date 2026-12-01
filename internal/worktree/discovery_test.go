package worktree

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/config"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name     string
		branch   string
		detached bool
		wantT    Type
		wantPR   int
	}{
		{name: "mono-pr-31640", branch: "pr-31640", wantT: TypePRReview, wantPR: 31640},
		{name: "mono-pr-1", branch: "pr-1", wantT: TypePRReview, wantPR: 1},
		{name: "os-pr-999", branch: "pr-999", wantT: TypePRReview, wantPR: 999},
		{name: "infra-images-pr-500", branch: "pr-500", wantT: TypePRReview, wantPR: 500},
		{name: "mono-pr-123", detached: true, wantT: TypePRReview, wantPR: 123},
		{name: "mono-feature-branch", branch: "mgreau/feature-branch", wantT: TypeFeature},
		{name: "mono-claude-skills", branch: "mgreau/claude-skills", wantT: TypeFeature},
		{name: "solo", wantT: TypeFeature},
		// Work streams whose name ends in -pr-<N> are not reviews of PR N.
		{name: "mono-fix-pr-65446", branch: "mgreau/fix-pr-65446", wantT: TypeFeature},
		{name: "mono-fix-pr-65446", branch: "fix-pr-65446", wantT: TypeFeature},
		{name: "mono-pr-123", branch: "mgreau/pr-123", wantT: TypeFeature},
		// The branch must be the review branch for the same PR.
		{name: "mono-pr-123", branch: "pr-124", wantT: TypeFeature},
		// No branch and not detached means unknown, not a review.
		{name: "mono-pr-123", wantT: TypeFeature},
		{name: "mono-pr-0", branch: "pr-0", wantT: TypeFeature},
	}

	for _, tt := range tests {
		t.Run(tt.name+"@"+tt.branch, func(t *testing.T) {
			gotT, gotPR := Classify(tt.name, tt.branch, tt.detached)
			if gotT != tt.wantT {
				t.Errorf("Classify(%q, %q, %v) type = %q, want %q", tt.name, tt.branch, tt.detached, gotT, tt.wantT)
			}
			if gotPR != tt.wantPR {
				t.Errorf("Classify(%q, %q, %v) pr = %d, want %d", tt.name, tt.branch, tt.detached, gotPR, tt.wantPR)
			}
		})
	}
}

func TestListForRepoClassifiesByBranch(t *testing.T) {
	basePath := t.TempDir()
	origin := filepath.Join(basePath, "mono")
	runRemovalGit(t, basePath, "init", "-b", "main", origin)
	runRemovalGit(t, origin, "config", "user.email", "test@example.com")
	runRemovalGit(t, origin, "config", "user.name", "Test")
	runRemovalGit(t, origin, "config", "commit.gpgsign", "false")
	writeRemovalFile(t, origin, "tracked", "base")
	runRemovalGit(t, origin, "add", "tracked")
	runRemovalGit(t, origin, "commit", "-m", "initial")
	runRemovalGit(t, origin, "worktree", "add", "-b", "pr-123", filepath.Join(basePath, "mono-pr-123"))
	runRemovalGit(t, origin, "worktree", "add", "-b", "mgreau/fix-pr-123", filepath.Join(basePath, "mono-fix-pr-123"))
	runRemovalGit(t, origin, "worktree", "add", "--detach", filepath.Join(basePath, "mono-pr-456"))

	cfg := &config.Config{Repos: map[string]config.RepoConfig{
		"mono": {FullName: "example/mono", BasePath: basePath},
	}}
	wts, err := ListForRepo(cfg, "mono")
	if err != nil {
		t.Fatal(err)
	}

	type got struct {
		kind Type
		pr   int
	}
	byName := make(map[string]got)
	for _, w := range wts {
		byName[w.Name] = got{w.Type, w.PRNumber}
	}
	want := map[string]got{
		"mono-pr-123":     {TypePRReview, 123},
		"mono-fix-pr-123": {TypeFeature, 0},
		"mono-pr-456":     {TypePRReview, 456},
	}
	for name, w := range want {
		if g, ok := byName[name]; !ok || g != w {
			t.Errorf("%s = %+v (listed %v), want %+v", name, g, ok, w)
		}
	}
}

func TestListForRepoIgnoresWorktreesOutsideBase(t *testing.T) {
	root := t.TempDir()
	basePath := filepath.Join(root, "base")
	origin := filepath.Join(basePath, "mono")
	runRemovalGit(t, root, "init", "-b", "main", origin)
	runRemovalGit(t, origin, "config", "user.email", "test@example.com")
	runRemovalGit(t, origin, "config", "user.name", "Test")
	runRemovalGit(t, origin, "config", "commit.gpgsign", "false")
	writeRemovalFile(t, origin, "tracked", "base")
	runRemovalGit(t, origin, "add", "tracked")
	runRemovalGit(t, origin, "commit", "-m", "initial")
	runRemovalGit(t, origin, "worktree", "add", "-b", "inside", filepath.Join(basePath, "mono-inside"))
	runRemovalGit(t, origin, "worktree", "add", "-b", "nested", filepath.Join(basePath, "nested", "mono-nested"))
	runRemovalGit(t, origin, "worktree", "add", "-b", "outside", filepath.Join(root, "elsewhere", "mono-outside"))

	cfg := &config.Config{Repos: map[string]config.RepoConfig{
		"mono": {FullName: "example/mono", BasePath: basePath},
	}}
	wts, err := ListForRepo(cfg, "mono")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, w := range wts {
		names = append(names, w.Name)
	}
	if len(names) != 1 || names[0] != "mono-inside" {
		t.Errorf("listed %v, want only mono-inside", names)
	}
}

func TestDirectlyUnderBase(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	inside := filepath.Join(base, "repo-feature")
	nested := filepath.Join(inside, "nested")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{nested, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	escape := filepath.Join(base, "escape")
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		inside:                         true,
		base:                           false,
		nested:                         false,
		outside:                        false,
		escape:                         false,
		filepath.Join(base, "missing"): true,
		filepath.Join(root, "missing"): false,
	} {
		if got := directlyUnderBase(path, base); got != want {
			t.Errorf("directlyUnderBase(%s) = %v, want %v", path, got, want)
		}
	}
}

func TestParseRepoFromName(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"mono-pr-31640", "mono"},
		{"mono-feature-branch", "mono"},
		{"os-pr-100", "os"},
		{"solo", "solo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseRepoFromName(tt.name)
			if got != tt.want {
				t.Errorf("ParseRepoFromName(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

func TestParseBranchFromName(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"mono-pr-31640", "pr-31640"},
		{"mono-feature-branch", "feature-branch"},
		{"mono-claude-skills", "claude-skills"},
		{"solo", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseBranchFromName(tt.name)
			if got != tt.want {
				t.Errorf("ParseBranchFromName(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

// Git lists the main worktree by its resolved path, while zen spells the
// clone from base_path as configured. When base_path goes through a symlink
// the two differ, and a plain string comparison let the clone itself through
// as a work stream: `zen work` listed it, and `zen cleanup` offered it for
// deletion once its last commit was older than --days.
func TestListForRepoSkipsMainWorktreeThroughSymlink(t *testing.T) {
	repoPath, alias := aliasedRepo(t)
	gitIn(t, repoPath, "worktree", "add", "-b", "pr-42", filepath.Join(alias, "origin-pr-42"))

	wts, err := ListForRepo(layoutCfg(alias, "", ""), "origin")
	if err != nil {
		t.Fatal(err)
	}
	if len(wts) != 1 || wts[0].Name != "origin-pr-42" {
		t.Fatalf("ListForRepo() = %+v, want only origin-pr-42", wts)
	}
	for _, w := range wts {
		if samePath(w.Path, repoPath) {
			t.Errorf("ListForRepo() listed the main clone %q as a worktree", w.Path)
		}
	}
}

// ListForRepo lists worktrees in both places zen creates them, whichever
// layout is configured, so a switch of worktree_layout does not hide the
// worktrees made under the old setting from `zen work`, `zen cleanup` and the
// daemon's merged-review cleanup. A worktree anywhere else, including one
// nested one level too deep, stays out.
func TestListForRepoIncludesBothLayouts(t *testing.T) {
	repoPath := testRepo(t)
	base := filepath.Dir(repoPath)
	gitIn(t, repoPath, "worktree", "add", "-b", "pr-1", filepath.Join(base, "origin-pr-1"))
	gitIn(t, repoPath, "worktree", "add", "-b", "pr-2", filepath.Join(repoPath, NestedDir, "origin-pr-2"))
	gitIn(t, repoPath, "worktree", "add", "-b", "deep", filepath.Join(repoPath, NestedDir, "x", "origin-deep"))
	gitIn(t, repoPath, "worktree", "add", "-b", "inrepo", filepath.Join(repoPath, "other", "origin-inrepo"))
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, repoPath, "worktree", "add", "-b", "pr-3", filepath.Join(elsewhere, "origin-pr-3"))

	for _, layout := range []string{config.LayoutSibling, config.LayoutNested} {
		wts, err := ListForRepo(layoutCfg(base, layout, ""), "origin")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, w := range wts {
			names = append(names, w.Name)
		}
		sort.Strings(names)
		if strings.Join(names, ",") != "origin-pr-1,origin-pr-2" {
			t.Errorf("%s: listed %v, want origin-pr-1 and origin-pr-2", layout, names)
		}
	}
}
