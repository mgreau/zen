package worktree

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/ui"
)

// Type classifies a worktree.
type Type string

const (
	TypePRReview Type = "pr-review"
	TypeFeature  Type = "feature"
)

// Worktree represents a discovered git worktree.
type Worktree struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Branch   string `json:"branch"`
	Type     Type   `json:"type"`
	PRNumber int    `json:"pr_number,omitempty"`
	Repo     string `json:"repo"`
}

var prPattern = regexp.MustCompile(`-pr-(\d+)$`)

// Classify reports whether a worktree is a PR review and, if so, for which PR.
//
// The directory name alone is not proof: a work stream can end in -pr-<N> too
// (zen work new mono fix-pr-123 creates mono-fix-pr-123 on branch
// <branch_prefix>/fix-pr-123). A review must also be checked out on the
// PRBranch zen creates for that same PR, or on a detached HEAD. branch is the
// checked-out branch name, empty when detached. Anything else is feature work,
// which the daemon's merged-review cleanup never touches.
func Classify(name, branch string, detached bool) (Type, int) {
	m := prPattern.FindStringSubmatch(name)
	if m == nil {
		return TypeFeature, 0
	}
	pr, err := strconv.Atoi(m[1])
	if err != nil || pr <= 0 {
		return TypeFeature, 0
	}
	if branch == PRBranch(pr) || (branch == "" && detached) {
		return TypePRReview, pr
	}
	return TypeFeature, 0
}

// ParseRepoFromName extracts the repo short name from a worktree directory name.
// e.g., "mono-pr-1234" -> "mono"
func ParseRepoFromName(name string) string {
	idx := strings.Index(name, "-")
	if idx < 0 {
		return name
	}
	return name[:idx]
}

// ParseBranchFromName extracts the branch suffix from a worktree directory name.
// e.g., "mono-feature-branch" -> "feature-branch"
func ParseBranchFromName(name string) string {
	idx := strings.Index(name, "-")
	if idx < 0 || idx+1 >= len(name) {
		return ""
	}
	return name[idx+1:]
}

// ListForRepo lists all worktrees for a given repository using `git worktree list`.
func ListForRepo(cfg *config.Config, repo string) ([]Worktree, error) {
	basePath := cfg.RepoBasePath(repo)
	if basePath == "" {
		return nil, nil
	}

	originPath := filepath.Join(basePath, repo)
	if _, err := os.Stat(filepath.Join(originPath, ".git")); os.IsNotExist(err) {
		return nil, nil
	}

	cmd := exec.Command("git", "worktree", "list")
	cmd.Dir = originPath
	out, err := cmd.Output()
	if err != nil {
		ui.LogDebug(fmt.Sprintf("git worktree list failed for %s: %v", repo, err))
		return nil, nil
	}

	var worktrees []Worktree
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		parts := strings.Fields(line)
		if len(parts) < 1 {
			continue
		}
		path := parts[0]

		// Skip the main worktree. Git prints it resolved; originPath is
		// spelled from base_path, which may go through a symlink.
		if samePath(path, originPath) {
			continue
		}

		// A repository can have linked worktrees anywhere on disk. Zen only
		// owns the ones it creates, directly in base_path or in the clone's
		// _worktrees directory, so ignore the rest; otherwise they are
		// listed, classified, and offered for cleanup and deletion as if Zen
		// had made them.
		if !zenOwned(path, basePath, originPath) {
			continue
		}

		// Extract branch from [branch] notation. A detached HEAD has none and
		// is printed as "(detached HEAD)" instead.
		branch := ""
		if idx := strings.Index(line, "["); idx >= 0 {
			if end := strings.Index(line[idx:], "]"); end >= 0 {
				branch = line[idx+1 : idx+end]
			}
		}
		detached := branch == "" && strings.Contains(line, "(detached HEAD)")

		name := filepath.Base(path)
		wtype, pr := Classify(name, branch, detached)

		wt := Worktree{
			Path:   path,
			Name:   name,
			Branch: branch,
			Type:   wtype,
			Repo:   repo,
		}
		if pr > 0 {
			wt.PRNumber = pr
		}
		worktrees = append(worktrees, wt)
	}

	return worktrees, nil
}

// zenOwned reports whether path is in one of the two places zen creates
// worktrees: directly in base_path (the sibling layout) or directly in the
// clone's NestedDir (the nested layout). Both count whichever layout is
// configured, so worktrees made under the previous setting are still listed
// and cleaned up after worktree_layout changes, as Resolve still finds them.
func zenOwned(path, basePath, originPath string) bool {
	return directlyUnderBase(path, basePath) || directlyUnderBase(path, filepath.Join(originPath, NestedDir))
}

// directlyUnderBase reports whether path, with symlinks resolved, is a direct
// child of base. A symlink inside base that points elsewhere does not count.
// A path that no longer exists, such as a prunable worktree, is judged by its
// parent directory so it can still be cleaned up.
func directlyUnderBase(path, base string) bool {
	parent := filepath.Dir(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		parent = filepath.Dir(resolved)
	}
	return canonicalPath(parent) == canonicalPath(base)
}

// canonicalPath resolves symlinks and makes p absolute, falling back to the
// unresolved form of p when it cannot be resolved.
func canonicalPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	if absolute, err := filepath.Abs(p); err == nil {
		p = absolute
	}
	return filepath.Clean(p)
}

// ListAll lists worktrees across all configured repositories.
func ListAll(cfg *config.Config) ([]Worktree, error) {
	var all []Worktree
	for _, repo := range cfg.RepoNames() {
		wts, err := ListForRepo(cfg, repo)
		if err != nil {
			ui.LogDebug(fmt.Sprintf("error listing worktrees for %s: %v", repo, err))
			continue
		}
		all = append(all, wts...)
	}
	return all, nil
}

// Stats holds worktree statistics.
type Stats struct {
	Total     int            `json:"total"`
	PRReviews int            `json:"pr_reviews"`
	Features  int            `json:"features"`
	ByRepo    map[string]int `json:"by_repo"`
}

// GetStats computes statistics across all worktrees.
func GetStats(cfg *config.Config) (*Stats, error) {
	wts, err := ListAll(cfg)
	if err != nil {
		return nil, err
	}

	stats := &Stats{
		Total:  len(wts),
		ByRepo: make(map[string]int),
	}
	for _, wt := range wts {
		switch wt.Type {
		case TypePRReview:
			stats.PRReviews++
		case TypeFeature:
			stats.Features++
		}
		stats.ByRepo[wt.Repo]++
	}
	return stats, nil
}
