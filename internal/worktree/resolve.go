package worktree

import (
	"bufio"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/ui"
)

// NestedDir holds worktrees inside the clone under the "nested" layout.
//
// The leading underscore is load-bearing, not decoration: the Go tool skips
// directories whose names begin with "_" or ".", so `go build ./...`,
// `go vet ./...`, and `go list ./...` do not descend into checked-out
// worktrees. Renaming this to something without the prefix would break
// ./... for every Go repo zen manages.
const NestedDir = "_worktrees"

// OriginPath returns the path to a repo's main clone. Empty when the repo
// is not configured. The clone never moves between layouts -- only the
// worktrees do.
func OriginPath(cfg *config.Config, repo string) string {
	basePath := cfg.RepoBasePath(repo)
	if basePath == "" {
		return ""
	}
	return filepath.Join(basePath, repo)
}

// NewPath returns where a worktree named name would be created for repo
// under the configured layout. It says nothing about what exists on disk;
// use Resolve to find a worktree that may already have been created.
func NewPath(cfg *config.Config, repo, name string) string {
	return layoutPath(cfg, repo, name, cfg.WorktreeLayoutFor(repo))
}

// layoutPath is where a worktree named name sits for repo under layout,
// spelled from base_path as configured. Empty when the repo is not
// configured.
func layoutPath(cfg *config.Config, repo, name, layout string) string {
	basePath := cfg.RepoBasePath(repo)
	if basePath == "" {
		return ""
	}
	if layout == config.LayoutNested {
		return filepath.Join(basePath, repo, NestedDir, name)
	}
	return filepath.Join(basePath, name)
}

// configuredSpellings lists every path a worktree named name could have
// under base_path as configured: the current layout first, then the other.
// A worktree created under the other layout has not moved when the setting
// changes, so its configured spelling has to stay recognisable too.
func configuredSpellings(cfg *config.Config, repo, name string) []string {
	current := cfg.WorktreeLayoutFor(repo)
	other := config.LayoutNested
	if current == config.LayoutNested {
		other = config.LayoutSibling
	}
	return []string{
		layoutPath(cfg, repo, name, current),
		layoutPath(cfg, repo, name, other),
	}
}

// Resolve returns the on-disk path of the worktree named name in repo.
//
// A worktree git has already registered at either configured spelling (see
// configuredSpellings) is found under whichever layout it was created with;
// the configured layout decides only where a *new* one goes. That asymmetry
// is the point. Computing the path from the layout alone would
// strand every worktree created under the previous setting, and it would do
// so silently: cleanup's os.Stat would miss the old path and take its
// "already removed" branch, reporting success without removing anything,
// while setup would find nothing and call `git worktree add` for a branch
// git already has checked out elsewhere -- rejected on every poll, through
// the full retry backoff, forever.
//
// Resolving through git instead makes both layouts work at once and makes
// switching reversible in both directions, which is what lets existing
// worktrees drain on their own rather than needing to be migrated.
func Resolve(cfg *config.Config, repo, name string) string {
	spellings := configuredSpellings(cfg, repo, name)
	if p := registeredPath(OriginPath(cfg, repo), name, spellings...); p != "" {
		return p
	}
	return spellings[0]
}

// samePath reports whether two paths name the same location, following
// symlinks. Git reports fully resolved paths while zen builds its own from
// base_path as the user wrote it, so a symlinked component anywhere above
// the repo (a symlinked home, /tmp on macOS) makes plain string comparison
// disagree about paths that are in fact identical.
//
// EvalSymlinks fails on a path that does not exist; a cleaned comparison is
// the best available answer then.
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		ra = filepath.Clean(a)
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		rb = filepath.Clean(b)
	}
	return ra == rb
}

// registeredPath finds a worktree by directory name among those git has
// registered for the clone at originPath, and returns it only when it is the
// same location as one of prefer, spelled as in prefer. It returns "" when
// there is none. A same-named worktree elsewhere on disk was not created by
// zen, and the callers (cleanup, review, setup) must not act on it.
//
// Prunable registrations -- git still lists the worktree but its directory
// is gone -- are skipped, so a stale entry from the old layout cannot pin a
// new worktree to it.
//
// The prefer spelling is returned rather than git's. Callers use this path
// as a map key for agent sessions (Claude encodes the worktree path into a
// directory name), so handing back a different string for an unchanged worktree would
// orphan its history. Resolve passes the configured spelling under both
// layouts, so switching worktree_layout does not respell a worktree reached
// through a symlinked base_path.
func registeredPath(originPath, name string, prefer ...string) string {
	if originPath == "" {
		return ""
	}

	cmd := exec.Command("git", "worktree", "list", "--porcelain")
	cmd.Dir = originPath
	out, err := cmd.Output()
	if err != nil {
		ui.LogDebug(fmt.Sprintf("git worktree list failed in %s: %v", originPath, err))
		return ""
	}

	var (
		matches  []string
		path     string
		prunable bool
	)
	// Porcelain output is one blank-line-separated record per worktree,
	// each opening with "worktree <path>"; flush the previous record when
	// the next one starts, and once more at EOF.
	flush := func() {
		if path != "" && !prunable && filepath.Base(path) == name && !samePath(path, originPath) {
			matches = append(matches, path)
		}
		path, prunable = "", false
	}
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			path = strings.TrimPrefix(line, "worktree ")
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			prunable = true
		}
	}
	flush()

	for _, m := range matches {
		for _, p := range prefer {
			if samePath(m, p) {
				return p
			}
		}
	}
	return ""
}
