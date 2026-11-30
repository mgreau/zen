package session

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Session represents an agent session file (Claude .jsonl or Codex rollout).
type Session struct {
	ID       string `json:"id"`
	Path     string `json:"path"` // absolute path to the session file on disk
	Modified int64  `json:"modified_epoch"`
	ModHuman string `json:"modified"`
	Size     int64  `json:"size"`
	SizeStr  string `json:"size_str"`
}

// FindSessions finds Claude sessions for a worktree path by scanning
// ~/.claude/projects/<encoded-path>/*.jsonl files.
//
// The directory name is lossy (my_app and my-app share one), so a session
// whose recorded cwd is outside the worktree is left out. A cwd under it
// counts (an imported session that was working in a subdirectory), and a
// session with no recorded cwd yet cannot be told apart and is kept.
func FindSessions(worktreePath string) ([]Session, error) {
	want := ResolvePath(worktreePath)
	claudeDir := ProjectDirPath(worktreePath)

	entries, err := os.ReadDir(claudeDir)
	if err != nil {
		return nil, nil // no sessions found
	}

	var sessions []Session
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}

		path := filepath.Join(claudeDir, entry.Name())
		if cwd, err := SessionCwd(path); err == nil && cwd != "" && !withinDir(want, ResolvePath(cwd)) {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".jsonl")
		sessions = append(sessions, Session{
			ID:       id,
			Path:     filepath.Join(claudeDir, entry.Name()),
			Modified: info.ModTime().Unix(),
			ModHuman: info.ModTime().Format("2006-01-02 15:04"),
			Size:     info.Size(),
			SizeStr:  formatSize(info.Size()),
		})
	}

	// Sort by modification time, newest first
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].Modified > sessions[j].Modified
	})

	return sessions, nil
}

// ProjectDir returns the Claude projects directory for a worktree path.
// Returns empty string if the directory doesn't exist.
func ProjectDir(worktreePath string) string {
	dir := ProjectDirPath(worktreePath)
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	return dir
}

// ProjectDirPath returns the Claude projects directory for a worktree path
// whether or not it exists on disk, so callers can create it (e.g. when
// migrating a session from another agent).
func ProjectDirPath(worktreePath string) string {
	return filepath.Join(os.Getenv("HOME"), ".claude", "projects", pathToClaudeProject(worktreePath))
}

// maxClaudeProjectName is the longest project directory name Claude Code
// uses before it truncates the name and appends a hash.
const maxClaudeProjectName = 200

// pathToClaudeProject converts a worktree path to the Claude projects directory name.
// Claude Code derives the name from the symlink-resolved path with every
// non-alphanumeric character replaced by '-' (not just '/' and '.'): on macOS
// /tmp/foo becomes -private-tmp-foo, and my_branch becomes my-branch.
// /Users/maxime.greau/git/cgr/repo-mono/mono-pr-123
// -> -Users-maxime-greau-git-cgr-repo-mono-mono-pr-123
//
// Symlinks are resolved as far as the path exists (see ResolvePath), so a
// worktree that was just removed still maps to the directory Claude used.
//
// Claude works in UTF-16 code units (it is JavaScript), so a character outside
// the BMP becomes two dashes. Names longer than 200 are cut to 200 and get
// "-" plus a hash of the unmunged path appended. Verified against the
// directory the native (Bun) build of Claude Code 2.1.329 created for a
// 223-character path.
func pathToClaudeProject(path string) string {
	b := mungePath(path)
	if len(b) <= maxClaudeProjectName {
		return b
	}
	return b[:maxClaudeProjectName] + "-" + claudePathHash(utf16.Encode([]rune(ResolvePath(path))))
}

// withinDir reports whether p is dir or inside it.
func withinDir(dir, p string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// sessionCwdScanLimit bounds how far SessionCwd reads. Claude records the cwd
// on its first conversation records; a file with none that early has none
// worth waiting for, and FindSessions runs on hot paths (status, daemon).
const sessionCwdScanLimit = 1 << 20

// SessionCwd returns the first cwd recorded in a Claude session file,
// reading only as far as that record (and at most sessionCwdScanLimit
// bytes), or "" when there is none.
func SessionCwd(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	r := bufio.NewReader(io.LimitReader(f, sessionCwdScanLimit))
	for {
		line, err := r.ReadBytes('\n')
		var rec struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Cwd != "" {
			return rec.Cwd, nil
		}
		if err == io.EOF {
			return "", nil
		}
		if err != nil {
			return "", err
		}
	}
}

// ResolvePath resolves symlinks in path. When path itself is gone (a
// worktree just removed, before its sessions are cleaned), the nearest
// existing ancestor is resolved and the rest appended, so the name still
// matches the one Claude derived while the directory existed.
func ResolvePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	rest := ""
	for dir := filepath.Clean(path); ; {
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
	}
}

// mungePath is the full, untruncated project name for path.
func mungePath(path string) string {
	units := utf16.Encode([]rune(ResolvePath(path)))
	b := make([]byte, len(units))
	for i, u := range units {
		if ('a' <= u && u <= 'z') || ('A' <= u && u <= 'Z') || ('0' <= u && u <= '9') {
			b[i] = byte(u)
		} else {
			b[i] = '-'
		}
	}
	return string(b)
}

// claudePathHash is Claude Code's short string hash: the 32-bit
// (h<<5)-h+unit recurrence over UTF-16 units, absolute value, base 36.
func claudePathHash(units []uint16) string {
	var h int32
	for _, u := range units {
		h = (h << 5) - h + int32(u)
	}
	n := int64(h)
	if n < 0 {
		n = -n
	}
	return strconv.FormatInt(n, 36)
}

func formatSize(bytes int64) string {
	switch {
	case bytes > 1048576:
		return fmt.Sprintf("%dMB", bytes/1048576)
	case bytes > 1024:
		return fmt.Sprintf("%dKB", bytes/1024)
	default:
		return fmt.Sprintf("%dB", bytes)
	}
}

// TokenUsage holds aggregated token counts from a session.
type TokenUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

// SessionDetail extends Session with parsed token usage and process status.
type SessionDetail struct {
	Session
	Model      string     `json:"model"`
	Tokens     TokenUsage `json:"tokens"`
	Running    bool       `json:"running"`
	LastActive time.Time  `json:"last_active"`
	AgeStr     string     `json:"age_str"`
}

// jsonLine is the minimal structure we parse from session .jsonl files.
type jsonLine struct {
	Message *jsonMessage `json:"message,omitempty"`
}

type jsonMessage struct {
	Model string     `json:"model,omitempty"`
	Usage *jsonUsage `json:"usage,omitempty"`
}

type jsonUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

// tailSize is the number of bytes to read from the end of a session file
// for fast (non-full) parsing.
const tailSize = 64 * 1024

// IsProcessRunning checks if a Claude process is running for the given session ID
// by looking for a process whose command line contains the session ID.
func IsProcessRunning(sessionID string) bool {
	cmd := exec.Command("pgrep", "-f", sessionID)
	err := cmd.Run()
	return err == nil
}

// IsProcessRunningInWorktree reports whether an agent process is alive for a
// worktree. It checks the process's cwd against worktreePath first, falling
// back to matching sessionID in the process's command line.
//
// The cwd check is the primary signal: a freshly launched session (started
// without --resume) never carries its own session ID in argv — Claude/Codex
// generate that ID internally after the process starts — so IsProcessRunning
// alone reports a false "not running" for every fresh session until it has
// been resumed at least once. Matching on cwd instead works from the first
// scan, since zen always launches the agent with the worktree as its
// working directory.
func IsProcessRunningInWorktree(binName, sessionID, worktreePath string) bool {
	if hasProcessWithCwd(binName, worktreePath) {
		return true
	}
	if sessionID == "" {
		return false
	}
	return IsProcessRunning(sessionID)
}

// hasProcessWithCwd reports whether any process named binName has cwd equal
// to dir (or its symlink-resolved form, since macOS reports /tmp paths under
// /private/tmp). Best-effort: any lookup failure (pgrep/lsof unavailable, no
// permission to inspect a process, no match) is treated as "no match", not
// an error — this must never block session scanning.
func hasProcessWithCwd(binName, dir string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resolvedDir := dir
	if r, rerr := filepath.EvalSymlinks(dir); rerr == nil {
		resolvedDir = r
	}

	for _, name := range processNames(binName) {
		out, err := exec.CommandContext(ctx, "pgrep", "-x", name).Output()
		if err != nil {
			continue
		}
		for _, pid := range strings.Fields(string(out)) {
			if cwd := processCwd(ctx, pid); cwd != "" && (cwd == dir || cwd == resolvedDir) {
				return true
			}
		}
	}
	return false
}

// processNames lists the process names binName can run under: the name
// itself and its Nix wrapper form. Nix installs bin/claude as a script that
// execs bin/.claude-wrapped; Linux /proc/<pid>/comm (which pgrep -x matches)
// then reads ".claude-wrapped", and so does macOS when the wrapped binary is
// launched without argv0 set to "claude".
func processNames(binName string) []string {
	if binName == "" || strings.HasPrefix(binName, ".") {
		return []string{binName}
	}
	return []string{binName, "." + binName + "-wrapped"}
}

// processCwd returns the current working directory of pid via lsof, or "" if
// it can't be determined.
func processCwd(ctx context.Context, pid string) string {
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-p", pid, "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n") {
			return strings.TrimPrefix(line, "n")
		}
	}
	return ""
}

// ParseSessionDetailTail reads the last tailSize bytes of a session file
// and extracts the model and most recent token usage. This is fast but may
// not capture all token usage from long sessions.
func ParseSessionDetailTail(path string) (model string, tokens TokenUsage, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", TokenUsage{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", TokenUsage{}, err
	}

	offset := int64(0)
	if info.Size() > tailSize {
		offset = info.Size() - tailSize
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", TokenUsage{}, err
	}

	// If we seeked into the middle of the file, skip the first partial line
	reader := bufio.NewReader(f)
	if offset > 0 {
		reader.ReadString('\n') // discard partial line
	}

	return parseLines(reader)
}

// ParseSessionDetailFull reads the entire session file and sums up all
// token usage. Slower but accurate for total counts.
func ParseSessionDetailFull(path string) (model string, tokens TokenUsage, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", TokenUsage{}, err
	}
	defer f.Close()

	return parseLines(bufio.NewReader(f))
}

// parseLines scans lines from a reader, extracting model and summing token usage.
func parseLines(reader *bufio.Reader) (string, TokenUsage, error) {
	var model string
	var tokens TokenUsage

	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		if line != "" {
			var jl jsonLine
			if json.Unmarshal([]byte(line), &jl) == nil && jl.Message != nil {
				if jl.Message.Model != "" {
					model = jl.Message.Model
				}
				if jl.Message.Usage != nil {
					tokens.InputTokens += jl.Message.Usage.InputTokens
					tokens.OutputTokens += jl.Message.Usage.OutputTokens
					tokens.CacheCreationInputTokens += jl.Message.Usage.CacheCreationInputTokens
					tokens.CacheReadInputTokens += jl.Message.Usage.CacheReadInputTokens
				}
			}
		}
		if err != nil {
			break
		}
	}

	return model, tokens, nil
}

// FormatTokenCount formats a token count in human-readable form (e.g. 1.2K, 3.5M).
func FormatTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// ShortenModel shortens a Claude model identifier.
// "claude-opus-4-6" -> "opus-4-6", "claude-sonnet-4-5-20250929" -> "sonnet-4-5"
func ShortenModel(model string) string {
	m := strings.TrimPrefix(model, "claude-")
	// Remove date suffixes like -20250929
	if idx := strings.LastIndex(m, "-20"); idx > 0 {
		m = m[:idx]
	}
	return m
}

// FormatAge returns a human-readable relative time string.
func FormatAge(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
