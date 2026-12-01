# Configuration

Zen reads `~/.zen/config.yaml`. Run `zen setup` for an interactive walkthrough, pass it flags for an [unattended install](#unattended-install), or edit the file directly.

## Minimal example

```yaml
repos:
  app:
    full_name: octo-sts/app
    base_path: ~/git/repo-octo-sts-app

authors:
  - mattmoor
  - wlynch
```

That's enough to start the daemon (`zen watch start`) and check your inbox (`zen inbox`). `authors` is who the daemon auto-creates worktrees for. You still get notified for other review requests; `zen review` can open those by hand.

## Full example

```yaml
repos:
  app:
    full_name: octo-sts/app
    base_path: ~/git/repo-octo-sts-app

authors:
  - mattmoor
  - wlynch

poll_interval: "5m"

# Which coding agent zen launches in worktrees: "claude" (default) or "codex".
agent: claude
claude_bin: claude   # executable used when agent: claude
codex_bin: codex     # executable used when agent: codex
remote_control: false  # launch every session with remote control on (see "Remote control")

terminal: iterm  # or "ghostty", "kitty", "macos", "tmux", or "agent-deck"; unset means tmux inside tmux, else iterm

# Prefix for feature branches created by `zen work new`.
# If unset, falls back to `git config user.name` (spaces → hyphens), then no prefix.
branch_prefix: mgreau

# Skip draft PRs in `zen inbox`, watch notifications, and the MCP inbox tool.
# Defaults to false (drafts are shown). Set to true to skip drafts so you don't
# review something that isn't ready. Override on a single run with
# `--ignore-drafts=false`. Watch does not refresh a hidden draft (or a closed
# PR); when the PR is ready again, SHA comparison catches up. A live check at
# reconcile time covers the race where a PR is queued while ready then drafted.
ignore_drafts: true

# Keep agent session history when `zen work delete` removes a worktree, so a
# finished conversation can still be read or resumed elsewhere. Defaults to
# false (session files are deleted with the worktree). Override on a single
# run with `--keep-sessions` or `--keep-sessions=false`.
keep_sessions_on_delete: true

watch:
  dispatch_interval: "10s"      # How often to process queued work
  cleanup_interval: "1h"        # How often to scan for merged PRs
  cleanup_after_merge: "1h"     # Time after a PR merges before its review worktree is removed
  session_scan_interval: "10s"  # How often to scan Claude session states
  concurrency: 2                # Parallel worktree setups
  max_retries: 5                # Max retry attempts for git failures

# Slack task watcher (opt-in, off by default) — see "Slack task watcher" below.
slack:
  enabled: true
  emoji: claudecode      # reaction name (no colons), default "claudecode"
  default_repo: mono     # short repo name worktrees are created in
  poll_interval: "5m"
  ack_reaction: eyes      # reaction added on pickup, default "eyes"
```

The daemon re-reads `config.yaml` on every poll tick. Changes to `poll_interval`, `authors`, `repos`, and other settings take effect without restarting.

On each poll, setup re-runs if GitHub's head SHA differs from the worktree. Linear updates fast-forward. Local edits and a live agent are left alone. A head that cannot be fast-forwarded onto — rewritten, or behind the worktree — waits for `zen review`, which asks before `reset --hard` and only from a terminal.

## Merged-review cleanup

Every `cleanup_interval`, the daemon removes the review worktree of each PR that merged at least `cleanup_after_merge` ago. The delay is a Go duration such as `30m` or `6h`, measured from GitHub's merge time; it defaults to `1h`, and `0s` removes the worktree on the next scan.

Only PR reviews are removed: worktrees named `<repo>-pr-<N>` that are checked out on the `pr-<N>` branch zen created, or on a detached HEAD. Work streams are never removed by the daemon, even when their name ends in `-pr-<N>`; `zen cleanup` is the manual command for those. PRs closed without merging are left alone too.

A merged review is kept, and the skip is logged, when any of these is true:

- It has local changes, or untracked files other than zen's generated context.
- An agent is running in it.
- `HEAD` has commits that the PR's last head on GitHub does not contain. Zen never pushes from a review worktree, so those commits exist only there.
- The comparison can't be made, for example because `pull/<N>/head` can't be fetched.

`cleanup_after_days` is deprecated and ignored. It delayed removal until a merged review had no new commits for that many days, which let merged reviews pile up.

## Repos

Each repo key (e.g. `app`) is a short name you choose — it doesn't have to match the GitHub repo name. It's used for worktree naming (`app-pr-42`), queue keys (`app:42`), and display. The `full_name` is the actual `owner/repo` used for GitHub API calls. The daemon polls review requests across every repo in this file.

If two orgs have a repo with the same name, pick different keys:

```yaml
repos:
  octo-app:
    full_name: octo-sts/app
    base_path: ~/git/repo-octo-sts-app
  other-app:
    full_name: other-org/app
    base_path: ~/git/other/repo-app
```

All repos and authors must be configured — there are no hardcoded defaults.

## Worktree layout

`worktree_layout` decides where zen creates worktrees:

```yaml
worktree_layout: nested        # "sibling" (default) or "nested"

repos:
  app:
    full_name: octo-sts/app
    base_path: ~/git/repo-octo-sts-app
    worktree_layout: sibling   # optional, overrides the global setting
```

| Value | Where a new worktree goes |
|-------|---------------------------|
| `sibling` (default) | `<base_path>/<name>` — beside the clone |
| `nested` | `<base_path>/<repo>/_worktrees/<name>` — inside the clone |

`nested` keeps the parent directory holding only repositories, makes it obvious which repo a worktree belongs to, and removes the worktrees along with the clone. Under `nested`, `base_path` means only where the clone lives — zen no longer writes anything beside it.

`_worktrees/` has to be ignored, or it shows as untracked in the main checkout. Where that exclusion lives is worth a moment, because `_worktrees/` describes how *you* work rather than anything about a particular project.

**Preferred: a user-level ignore.** One line covers every repo, and zen then writes into none of them:

```bash
echo '_worktrees/' >> ~/.config/git/ignore
```

Git reads that path with no configuration — you do not need to set `core.excludesFile`. If you have set it, append to whatever it points at instead.

**Fallback: per-clone.** If the path is not ignored when zen creates a nested worktree, it appends `_worktrees/` to that clone's `.git/info/exclude` and logs a note pointing at the user-level file. That keeps `nested` working out of the box, at the cost of an entry in each repo zen manages.

Your committed `.gitignore` is never modified either way: zen works on repos you may not own, and excluding a zen-owned path there would mean a commit to someone else's project.

zen checks with `git check-ignore` rather than by reading `.gitignore`, since a negated pattern (`!_worktrees`) or a `core.excludesFile` entry changes the answer invisibly. If the path still is not ignored after zen tries, it warns — that is the one case you have to resolve by hand.

`nested` puts every worktree inside the clone's directory tree, so anything that walks that tree sees them. The per-repo override exists for repos where that is wrong:

- **Docker builds.** A build context honours `.dockerignore`, not `.gitignore`, so it copies every worktree into the image.
- **Test runners and watchers.** pytest, jest, tsc and IDE file watchers walk every worktree unless their own config excludes `_worktrees/`, so they collect duplicate tests and watch far more files.
- **Claude Code's CLAUDE.md lookup.** Claude Code also reads `CLAUDE.md` from parent directories, so a review agent in a nested worktree reads the main checkout's `CLAUDE.md` as well as the PR's.
- **Deleting the clone.** `rm -rf` of the clone removes all its worktrees with it, uncommitted work included.

`rg` and the Go tool are both fine: `rg` respects `.gitignore`, and `go build ./...` skips `_`-prefixed directories.

**Changing this setting does not move existing worktrees, and does not need to.** zen looks a worktree up in git at both the sibling and nested paths before falling back to the layout, and lists and cleans worktrees in both places, so worktrees created under the old setting keep working — review worktrees are cleaned up `cleanup_after_days` after merge and feature worktrees go through `zen cleanup`, so the old layout empties itself. Moving one by hand is not recommended: agent sessions are keyed by worktree path, so `git worktree move` orphans the history `zen review resume` and `zen work resume` depend on.

## Agent

`agent: claude` (default) or `agent: codex` selects the coding agent zen launches in each worktree. Override per command with `--agent`:

```bash
zen review 42 --agent codex
zen work new app my-feature --agent codex
zen review resume 42 --agent codex
```

What changes per agent:

| | `claude` | `codex` |
|--|----------|---------|
| Launch / resume | `claude … --resume <id>` | `codex … / codex resume <uuid>` |
| Model flag | `--model` | `-m` |
| Context file | `CLAUDE.local.md` | `AGENTS.md`, or `.zen/PR_CONTEXT.md` if the repo already ships an `AGENTS.md` |
| Slash-command prompts | `~/.claude/commands/` | `~/.codex/prompts/` |
| Sessions on disk | `~/.claude/projects/<encoded-path>/*.jsonl` | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` |

zen never overwrites a repo's committed `AGENTS.md`; if one exists, the context goes to `.zen/PR_CONTEXT.md` instead. The zen-owned `.zen/` directory is added to the repo's shared `info/exclude` (git has no per-worktree exclude file), while an injected `AGENTS.md` shows as an untracked file — the same way Claude's injected `CLAUDE.local.md` does. The `--model` value is passed through verbatim, so use model names your chosen agent understands (e.g. `opus` for Claude, `gpt-5-codex` for Codex).

Note that the background daemon always uses the **configured** agent: if you run `zen review 42 --agent codex` while `agent: claude` is set in config, the daemon's context injection and session tracking for that worktree still act as Claude. Set `agent:` in config when switching agents for more than a one-off session.

`zen agent status` (and the `zen_agent_status` MCP tool) is the exception to single-agent behaviour: it lists sessions from **all** agents in one table with an AGENT column; pass `--agent claude|codex` to narrow it. "waiting" detection comes from the daemon's snapshot and is only available for the configured agent — other agents' sessions show as running/stopped.

### Remote control

`remote_control: true` (default `false`) launches every agent session zen starts or resumes — `zen review`, `zen work`, the resume commands, and Slack-triggered sessions — so it can be driven from another device:

| | `claude` | `codex` |
|--|----------|---------|
| How | `claude --remote-control …` | zen brings up Codex's app-server daemon with remote control, then launches `codex --remote unix:// -C <worktree> …` |
| Scope | per session | one daemon shared by all sessions; each TUI attaches to it |

Codex has no per-session switch: remote control belongs to its (experimental) app-server daemon. Right before opening each tab, zen runs `codex app-server daemon enable-remote-control` and `codex app-server daemon start` (both no-ops when already done), with their output appended to `~/.zen/state/codex-daemon.log` (mode 0600; truncated at the next launch once it exceeds 1 MiB). The daemon runs from `/` in its own session, so it outlives the tab that started it and never makes a worktree look busy; `-C <worktree>` keeps each session in its own worktree. zen resolves `codex_bin` to an absolute path (expanding `~/`) and uses it both to start the daemon and to launch the session; this needs `codex_bin` to name an executable, not a shell command like `npx codex`. If the daemon cannot be brought up, zen prints a warning and launches Codex without remote control. Commands printed by `--no-iterm` never start the daemon, so they launch Codex locally.

Things to know about the shared Codex daemon:

- **Scope.** While remote control is on, every thread in the shared daemon can be driven from a paired device, not just the ones zen started (for example, threads you started with `codex` outside zen against the same daemon).
- **Environment.** Codex runs tools inside the daemon, which keeps the environment (`PATH`, tool-manager shims, credentials included) of whichever process started it — the first `zen` command or `zen watch` that launched a Codex session — not the terminal each session opens in. If `zen watch` runs with a minimal `PATH` (e.g. under launchd), start the daemon yourself from a full shell with `codex app-server daemon start` before the first Slack-triggered session, or restart it with `codex app-server daemon restart`.
- **Upgrades.** A daemon that is already running is left alone, so after upgrading Codex it keeps running the old build while new sessions use the new one. Run `codex app-server daemon restart` after an upgrade.
- **Session detection.** A remote Codex thread runs inside the daemon, not in the terminal tab. zen detects a live session by its process in the worktree, so a thread that keeps running after its tab closes (for example, driven from a paired device) shows as stopped, and the worktree counts as idle for cleanup and fast-forward.
- **Persistence.** `enable-remote-control` is a Codex setting that outlives zen, and zen re-applies it on every Codex launch while `remote_control` is on. Turning `remote_control` off in zen does not turn it off in Codex; run `codex app-server daemon disable-remote-control` (or `... stop`) for that. Pair a device with `codex remote-control pair`.

### Session migration between agents

`zen review resume`/`zen work resume` can carry a session across agents: when the selected agent has no session for the worktree but the other agent does, zen offers to migrate the most recent one and resume it (pass `--migrate` to skip the prompt). Claude → Codex goes through Codex's own importer via `codex app-server` (with its limits: last 30 days, ~50 most recent sessions); Codex → Claude is a zen-side translation of the rollout into a Claude session file (shell calls become `Bash` tool history, other tool calls become annotated text, encrypted reasoning is dropped, and files are capped below Claude's 5 MB resume threshold). Migration formats were verified against Claude Code 2.1.200 and Codex CLI 0.142.0; both agents' session formats are undocumented internals, so a future agent update can require adjustments. Deep dive: [session-migration.md](session-migration.md).

## Agent stacks

An agent stack is an executable launcher that brings its own harness and plugins and passes every argument through to the harness. zen can start and resume each session through a stack instead of running `claude` or `codex` directly. The output of [agent-pkgs](https://github.com/agent-stacks/agent-pkgs)' `mkAgentStack` (`result/bin/<name>`) is one; any executable that forwards its arguments works.

```yaml
stack: ~/stacks/default/bin/work                 # all sessions
review_stack: ~/stacks/review/bin/zen-review     # PR reviews only

repos:
  app:
    full_name: octo-sts/app
    base_path: ~/git/repo-octo-sts-app
    stack: app-work                              # a bare name is looked up on PATH
    review_stack: ~/stacks/app-review/bin/review
```

`stack` and `review_stack` each take a path to an executable (a leading `~` is expanded) or a bare name looked up on `PATH`. They are valid at the top level and under each `repos.<name>` entry. `zen review`, `zen review resume`, `zen work new` and `zen work resume` also take `--stack <value>`, which beats every config key:

```bash
zen review 42 --stack ~/stacks/review/bin/zen-review
zen work new app my-feature --stack app-work
```

The first value set wins, highest first:

| Session | Precedence |
|---------|------------|
| PR review | `--stack`, `repos.<name>.review_stack`, `repos.<name>.stack`, `review_stack`, `stack` |
| Feature work (including Slack tasks) | `--stack`, `repos.<name>.stack`, `stack` |

With nothing set, zen launches `claude_bin` / `codex_bin` exactly as before. When a stack is used, `zen review` and `zen work` print a `Stack: <value>` line. A value that does not exist, is not executable, or is not on `PATH` fails the command before any worktree or terminal tab is created, naming the value and the flag or key it came from.

The watch daemon resolves a stack itself when it launches a Slack task, so a bare name is looked up on the daemon's `PATH` and a relative path is resolved against the daemon's working directory, not your current shell's. `zen watch start` runs the daemon in your home directory with the environment of the shell that started it, and that `PATH` stays fixed until the daemon restarts. A value that works from your shell can therefore fail every Slack task. When the Slack watcher is on, set `stack` (and `repos.<name>.stack` for `slack.default_repo`) to an absolute path or a `~/...` path. If a Slack task's stack does not resolve, the daemon creates no worktree, logs the error, and DMs you the value, the key it came from, and a link to the thread, once per task and error.

The model, prompt and `--resume <id>` arguments reach the stack unchanged. The stack runs in place of the agent binary, so the harness behind it must match `agent:`. zen builds the command in the configured agent's syntax and discovers sessions, token usage and the context file per agent, so a Claude Code stack under `agent: codex` gets Codex flags and resume never finds its sessions.

A stack stages its plugins in `./.agent-stacks/` in the current directory by default, which would land inside the worktree and make zen refuse to remove it. zen therefore exports `AGENT_STACKS_DIR=<zen home>/stacks/<worktree directory name>` (`~/.zen/stacks/` unless `ZEN_HOME` is set) so staging happens outside the worktree. zen deletes that directory when it removes the worktree, and a failure to delete it never fails the removal.

`claude_bin` and `codex_bin` keep their meaning: zen still uses them for everything that is not launching a session, such as session migration through `codex app-server`.

### Example: a Nix stack

```nix
{
  inputs.agent-pkgs.url = "github:agent-stacks/agent-pkgs";

  outputs = { self, agent-pkgs }:
    let
      system = "aarch64-darwin";
      pkgs = agent-pkgs.packages.${system};
    in {
      packages.${system}.default = agent-pkgs.lib.${system}.mkAgentStack {
        name = "zen-review";
        harness = pkgs.claude-code;
        plugins = [ pkgs.agent-plugin-github ];
      };
    };
}
```

Build it with `nix build` and point zen at `result/bin/zen-review` (or a path under `/nix/store`).

## Terminal

`terminal: iterm`, `terminal: ghostty`, `terminal: kitty`, `terminal: macos`,
`terminal: tmux`, or `terminal: agent-deck`. When `terminal` is unset, zen uses
`tmux` if it runs inside a tmux session (`$TMUX` is set) and `iterm` otherwise.

For Ghostty tab creation on macOS:

1. **Ghostty must be running** — open it manually before invoking zen.
2. **Accessibility permissions** — System Preferences → Security & Privacy → Accessibility.
3. **Automation permissions** — System Preferences → Security & Privacy → Automation.
4. **Ghostty focus** — the window should be focused for reliable tab creation.

If any of these aren't met, zen falls back to opening new windows.

kitty (Linux and macOS) opens each session in a new OS window. When zen runs
from inside kitty with `allow_remote_control yes` set in `kitty.conf` (or a
socket configured via `listen_on`), the window is opened from the running
kitty instance; otherwise zen starts a separate kitty instance per session.

`terminal: macos` uses the built-in macOS Terminal.app. If Terminal already has
a window, zen opens a new tab via Cmd+T (needs Accessibility, same as Ghostty);
if none exist, or tab creation fails, it opens a new window. macOS-only.

`terminal: tmux` opens each session as a new window in the tmux session zen
runs in, named after the worktree directory. It suits a remote host reached
over ssh, such as a cloud workstation, where there is no terminal application
to drive. The command runs through your login shell (`$SHELL -l -c`), and the
window keeps a shell in the worktree when the agent exits. Outside tmux, zen
reports an error; use `--no-terminal` there instead.

zen tags each window it opens with the window option `@zen-worktree`, so one
worktree gets one window. Opening a worktree that already has a window, as
`zen review resume` or `zen work resume` do, reuses it. If the window is at its
shell prompt, the agent starts there. If something is still running in it, or
you split it into several panes, zen only switches to it and says so. Windows the daemon opens for Slack tasks open in the
background, so they don't take focus from the window you're typing in.

### Highlighting windows that need you

zen keeps the window option `@zen-status` on each of its windows. The value is
`running`, `waiting` (the agent needs you), or `stopped`. Two things set it:

- For Claude, hooks that zen passes with `--settings` when it opens the agent
  in a tmux window. They set the status as soon as Claude starts, finishes a
  turn or asks for a permission, and when you reply, and mark it `stopped`
  when Claude exits. Nothing is written into
  the worktree, your own hooks still run, and the commands zen prints for
  `--no-terminal` don't include them.
- The daemon's session scan. This works for every agent, after a delay of up
  to `session_scan_interval` plus the idle threshold. Where Claude's hooks set
  the status, the daemon marks the window `stopped` once Claude exits, and
  `waiting` after a turn you interrupted with Esc, which no hook reports. It
  tells that from a long, quiet tool by the interrupt marker Claude records
  in the session. A session idle for 10 minutes is marked `waiting` whatever
  the hooks last said, for waits no hook reports, unless its last step is a
  tool call still running, such as a subagent.

After you approve a permission, the window stays `waiting` until the
approved tool finishes: no hook fires on the approval itself.

The daemon reaches tmux the way any tmux client does: through `$TMUX` if it
was started inside tmux, else the default server. If you run tmux on a custom
socket (`tmux -L` or `-S`), start the daemon from inside that tmux, or it
won't find the windows to update.

tmux doesn't style windows by user options on its own. Add something like this
to `~/.tmux.conf`:

```tmux
# Mark waiting windows in the status line.
set -g window-status-format '#{?#{==:#{@zen-status},waiting},#[reverse]● ,}#I:#W#F#[default]'
# prefix + W: pick from the windows waiting on you.
bind W choose-tree -Zw -f '#{==:#{@zen-status},waiting}'
```

`terminal: agent-deck` opens each session in
[agent-deck](https://github.com/asheshgoplani/agent-deck) instead of a terminal
tab. zen runs `agent-deck launch` with the same command it would type into a
tab, so the session appears in agent-deck's TUI under the `zen` group, titled
after the worktree directory. agent-deck recognises a leading `claude` or
`codex` and tracks the session as that tool, keeping zen's model and prompt
arguments; a launch through an env prefix runs as a shell session. Set
`AGENTDECK_PROFILE` to pick the agent-deck profile. agent-deck allows one
session per worktree: resuming replaces one whose process has exited and
refuses to start a second agent beside a live one, printing the
`agent-deck session attach` command instead. Deleting a worktree (`zen review
delete`, `zen work delete`, `zen cleanup`, or the daemon's merged-review
cleanup) also removes its agent-deck session, if the session's process has
exited; a session still running is left in place with a warning. Only the
session zen opened is touched: group `zen`, titled after the worktree
directory, at the worktree path. Needs `agent-deck` on `PATH`; works wherever
agent-deck does, macOS and Linux.

## Slack task watcher

An opt-in daemon loop that polls for the user's own emoji reaction (`slack.emoji`, default `claudecode`) via `reactions.list`, then for each new hit: adds an ack reaction in-thread (`slack.ack_reaction`, default `eyes`), fetches the thread, creates a feature worktree in `slack.default_repo` from `origin/main`, and immediately launches the agent in a terminal tab with the thread as the initial prompt — the launched session does all the "figure out what to do" work, not the daemon. Unlike the PR-review flow, this does open a terminal tab automatically: a Slack reaction is a deliberate, comparatively rare signal, not the high-volume PR-review firehose.

When that worktree's session later goes idle ("waiting", the same signal that drives the desktop `notify.SessionWaiting`), the daemon also sends a Slack DM to the user with the worktree name, resume command, and a link back to the original thread. That DM stops once the task is actually done: either a merged PR from the worktree's branch, or the configured `slack.done_emoji` (default `done_check`) reacted onto the original message.

Setup:

1. `slack.enabled: true` in config, plus `slack.default_repo` (required — no hardcoded default).
2. Create a Slack app (a dedicated personal one is recommended over reusing a shared org bot) with these token scopes: `reactions:read`, `channels:history`, `groups:history`, `im:history`, `mpim:history`, `chat:write`.
3. Export the resulting token as `ZEN_SLACK_TOKEN` in the environment the daemon starts in (`zen watch start` inherits your shell's env). The token is never written to `config.yaml` or any state file.

Slack tasks launch through the work-session stack (`repos.<name>.stack`, then `stack`), like `zen work new`; see [Agent stacks](#agent-stacks) for why the value should be an absolute or `~/...` path here.

If `slack.enabled` is true but `ZEN_SLACK_TOKEN` is unset, or `auth.test` fails at startup, the daemon logs a warning and runs with the Slack watcher disabled rather than failing to start.

## Environment

`ZEN_HOME` overrides the config/state directory (default `~/.zen`). Functional tests and a second daemon use this so they do not share `config.yaml` or `last_check.json` with a day-to-day install.

## State files

All state lives in `~/.zen/state/` (or `$ZEN_HOME/state/`):

| File | Purpose |
|------|---------|
| `watch.pid` | Daemon PID |
| `watch.log` | Daemon logs (rotated at 10MB; previous log kept as `watch.log.1`) |
| `last_check.json` | Last GitHub poll: timestamp, inbox count, `notified_new` (`repo:n` keys already announced), `applied_shas` (last-seen worktree HEAD) |
| `pr_cache.json` | PR titles/authors for display |
| `sessions.json` | Cached agent session states (updated every 10s by daemon) |
| `slack_seen.json` | Message keys already processed by the Slack task watcher |
| `slack_origins.json` | Worktree path → originating Slack thread, for the completion DM |

## Upgrading

Install the new binary and restart the daemon so it is the process that actually polls GitHub. There is no migrate command and `config.yaml` does not need to change.

```bash
make build                 # or however you install zen
zen watch stop
zen watch start
```

Existing review worktrees stay in place. On the next poll they fast-forward if GitHub has moved and the tree is idle. In-flight reviews (local edits or a live agent) are left alone. You will not get a second “new review request” for PRs that were already in the inbox. If an author force-pushed while you were away, run `zen review <n>` — it asks before resetting.

`cleanup_after_days` can stay in `config.yaml`; it is ignored. After the restart, the first cleanup scan (one `cleanup_interval` later) removes every review whose PR merged more than `cleanup_after_merge` ago and passes the checks in [Merged-review cleanup](#merged-review-cleanup).

Older zen wrote `seen_prs` (PR numbers only) in `last_check.json`. The first poll after upgrade absorbs that list into `notified_new` and never writes `seen_prs` again.

## Unattended install

`zen setup` runs without prompting when given the config as flags or as a file, for machine provisioning (cloud-init, Ansible, dotfiles, a Nix activation script):

```bash
zen setup \
  --repo 'app=octo-sts/app:~/git/repo-octo-sts-app' \
  --repo 'wolfi-dev/os:~/git/repo-os' \
  --author mattmoor,wlynch \
  --terminal tmux

# or install a config file you manage yourself (comments are kept)
zen setup --config-file ./zen-config.yaml
generate-config | zen setup --config-file -
```

| Flag | Meaning |
|------|---------|
| `--repo [short=]owner/name:base_path` | A repository (repeatable). `short` defaults to `name`. Quote the value to keep `~` literal; zen expands it when it loads the config. |
| `--author <login>` | GitHub username for PR filtering (repeatable or comma-separated) |
| `--agent claude\|codex` | Coding agent, default `claude` |
| `--terminal iterm\|ghostty\|kitty\|macos\|tmux` | When omitted, zen picks at runtime: `tmux` inside a tmux session, `iterm` otherwise |
| `--branch-prefix <prefix>` | Feature branch prefix, default git `user.name` |
| `--config-file <path>` | Install this file (`-` for stdin) instead of building one from flags. Cannot be combined with the flags above. |
| `--force` | Replace an existing config that differs |
| `--skip-prompts` | Do not install the agent's slash-command prompts |
| `--non-interactive` | Never prompt, even with no other flags (fails instead) |

Behaviour suited to provisioning:

- **Idempotent.** If `~/.zen/config.yaml` already configures zen the same way, setup leaves it alone and exits 0. From flags, that means the same settings once defaults are applied, so a re-run still succeeds after an upgrade adds config keys. With `--config-file`, the file must be identical, since setup installs it as given. Otherwise setup exits 1 without touching the file, unless you pass `--force`, which replaces it, hand edits included. Slash-command prompts that are already installed are kept.
- **Minimal.** Setup from flags writes only the values you give, so everything else follows zen's defaults, including defaults a later release changes.
- **Validated up front.** The config is checked with the rules `zen` uses to load it. It also needs at least one repo whose short name is letters, digits, `.`, `_` or `-` (it names worktree directories), with an `owner/name` `full_name` and a `base_path`. Unknown keys such as a misspelt `authers:` are errors too, and so is a file with more than one YAML document (`---`), since zen reads only the first. A bad value fails the install rather than the first command after it. Interactive `zen setup` applies the same rules and asks again on a bad answer.
- **Atomic.** The file is written to a temporary file, flushed to disk and renamed, so a running daemon never reads a partial config and a crash right after provisioning cannot leave an empty one. If `~/.zen/config.yaml` is a symlink (stow, chezmoi, home-manager), setup writes to the link's target, even one that does not exist yet, and keeps the link and the file's permissions. Running as root, setup refuses to follow a symlink that root does not own, so another user cannot redirect root's write.
- **No hang without a terminal.** Interactive `zen setup` with stdin closed (for example `</dev/null`) exits with an error instead of waiting forever.
- **Run it as the user who runs zen.** Setup writes `~/.zen` and the agent's prompts under `$HOME`, and the files it creates belong to whoever runs it. Provisioning that runs as root should switch to the target user first: `sudo -u alice -H zen setup ...`, or `become_user: alice` in Ansible. Pointing `HOME` or `ZEN_HOME` at another user's home from root leaves root-owned files there that the user's daemon cannot write.
- `ZEN_HOME` moves the config and state directory away from `~/.zen`, for example to test a config without touching your own.

Setup does not authenticate GitHub or start the daemon. Run `gh auth login --with-token` (or set `GH_TOKEN`) and `zen watch start` as separate provisioning steps.
