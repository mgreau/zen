// Package gitrepo inspects a local git clone and describes it in the terms
// zen's config uses: a short name, a GitHub full name, and a base path.
package gitrepo

import (
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Info describes a local clone in the shape of a config repo entry.
type Info struct {
	Short    string // clone directory name, used as the config key
	FullName string // GitHub owner/repo
	BasePath string // parent directory of the clone (where worktrees go)
	Remote   string // remote the full name came from ("upstream" or "origin")
}

// Detect inspects the git repository containing dir and infers the config
// entry zen would need for it. The full name is taken from the upstream
// remote when one exists (for forks, PRs live on the upstream repo),
// falling back to origin.
func Detect(dir string) (Info, error) {
	root, err := gitOutput(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return Info{}, fmt.Errorf("%s is not inside a git repository", dir)
	}

	// A linked worktree's directory name and parent say nothing about the
	// main clone, so registering from one would produce a bogus entry.
	gitDir, _ := gitOutput(root, "rev-parse", "--git-dir")
	commonDir, _ := gitOutput(root, "rev-parse", "--git-common-dir")
	if gitDir != "" && commonDir != "" && absPath(root, gitDir) != absPath(root, commonDir) {
		return Info{}, fmt.Errorf("%s is a linked worktree — run this from the main clone", root)
	}

	// Read the URL as configured, not through `git remote get-url`, which
	// applies url.<base>.insteadOf rewrites: a rewrite to a mirror or proxy
	// would hide the github.com URL ParseRemote needs.
	remote := "upstream"
	remoteURL, err := gitOutput(root, "config", "--get", "remote.upstream.url")
	if err != nil {
		remote = "origin"
		remoteURL, err = gitOutput(root, "config", "--get", "remote.origin.url")
		if err != nil {
			return Info{}, fmt.Errorf("no upstream or origin remote in %s", root)
		}
	}

	fullName, err := ParseRemote(remoteURL)
	if err != nil {
		return Info{}, fmt.Errorf("remote %s: %w", remote, err)
	}

	return Info{
		Short:    filepath.Base(root),
		FullName: fullName,
		BasePath: filepath.Dir(root),
		Remote:   remote,
	}, nil
}

// scpLikeRe matches scp-style remotes such as git@github.com:owner/repo.git,
// capturing the host and the path.
var scpLikeRe = regexp.MustCompile(`^(?:[\w.-]+@)?([\w.-]+):(.+)$`)

// githubHosts are the hosts a github.com remote can use. zen watches
// github.com, so a GitLab or GitHub Enterprise remote with the same
// owner/repo must not be mistaken for it.
var githubHosts = map[string]bool{
	"github.com":     true,
	"www.github.com": true,
	"ssh.github.com": true, // SSH over port 443
}

// ParseRemote extracts the "owner/repo" full name from a github.com remote
// URL. It accepts https://, ssh://, git:// and scp-style (git@host:owner/repo)
// forms, with or without a trailing .git. Any other host is an error,
// including an SSH config alias such as git@github-work:owner/repo, since
// the alias does not say which host it stands for.
func ParseRemote(remoteURL string) (string, error) {
	remoteURL = strings.TrimSpace(remoteURL)

	var host, repoPath string
	if strings.Contains(remoteURL, "://") {
		u, err := url.Parse(remoteURL)
		if err != nil || u.Host == "" {
			return "", fmt.Errorf("cannot parse remote URL %q", remoteURL)
		}
		host, repoPath = u.Hostname(), u.Path
	} else if m := scpLikeRe.FindStringSubmatch(remoteURL); m != nil {
		host, repoPath = m[1], m[2]
	} else {
		return "", fmt.Errorf("cannot parse remote URL %q", remoteURL)
	}
	if !githubHosts[strings.ToLower(host)] {
		return "", fmt.Errorf("remote URL %q is not on github.com (host %q); add the repo to ~/.zen/config.yaml by hand if it is", remoteURL, host)
	}

	repoPath = strings.TrimSuffix(strings.Trim(repoPath, "/"), ".git")
	parts := strings.Split(repoPath, "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" || parts[len(parts)-2] == "" {
		return "", fmt.Errorf("remote URL %q has no owner/repo path", remoteURL)
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1], nil
}

// gitOutput runs git in dir and returns its trimmed stdout.
func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// absPath resolves p against base when p is relative.
func absPath(base, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}
