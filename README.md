# zen

> Review PRs and ship features in parallel — each one in its own Claude-ready worktree.

You're reviewing more PRs and starting more features than ever, because [Claude Code](https://docs.anthropic.com/en/docs/claude-code) makes each one faster. But your IDE and your shell still want one branch at a time. Zen fixes that mismatch.

For every PR in your review queue and every feature you're working on, zen creates a dedicated git worktree with Claude pre-armed: PR context injected as `CLAUDE.local.md` (never touching the repo's own `CLAUDE.md`), the right slash command installed, terminal tab opened on demand. A background daemon watches GitHub, prepares review worktrees silently as PRs come in, fast-forwards them when the PR head moves, and removes them a few days after merge. Open a tab when you're ready — everything is already set up.

![zen dashboard](docs/zen-dashboard.png)

## Table of contents

- [Quick start](#quick-start)
- [What needs your attention?](#what-needs-your-attention)
- [Review a PR](#review-a-pr)
- [Work on a feature](#work-on-a-feature)
- [Where am I?](#where-am-i)
- [How it works](#how-it-works)
- [Configuration](#configuration)
- [MCP server](#mcp-server)
- [Context injection](#context-injection)
- [Prerequisites](#prerequisites)
- [Building](#building)

## Quick start

```bash
git clone https://github.com/mgreau/zen.git && cd zen
flox activate                     # Go 1.27, git, gh, make — or install those yourself
make build && mv zen ~/bin/       # or anywhere on your PATH

gh auth login
zen setup                          # interactive: repos, authors, daemon settings
zen watch start                    # background daemon polls GitHub for PRs
zen inbox                          # see what needs your attention
```

- Alternatively, skip `mv zen ~/bin` and [install with Nix](#install-with-nix).
- Provisioning a machine? `zen setup --repo owner/name:~/git/path --author you` runs unattended. See [docs/configuration.md](docs/configuration.md#unattended-install).

When a PR shows up in your inbox, `zen review <number>` opens that PR in a new terminal tab with Claude pre-armed and the PR context loaded. See [Prerequisites](#prerequisites) for what to install first.

## What needs your attention?

`zen inbox` is your daily triage. Three classes of PRs land here:

- **Reviews waiting on you** — PRs from configured authors, plus any explicit review requests.
- **Your own approved-but-unmerged PRs** — signed off, ready to land.
- **Open PRs touching paths you watch** — for staying aware of areas you care about.

```bash
zen inbox                       # everything, filtered by configured authors
zen inbox --all                 # from all authors
zen inbox --path pkg/sts        # PRs touching specific paths
zen inbox --repo other-repo     # different repo
zen inbox --ignore-drafts       # skip drafts on this run (or set ignore_drafts: true in config)
```

Drafts are shown by default. To skip drafts permanently, set `ignore_drafts: true` in your config — see [docs/configuration.md](docs/configuration.md). The `--ignore-drafts` flag overrides the config for a single run.

Example output:

```
───────────────────────────────────────────────────────────────
  Legend  W = Worktree
       * = local worktree exists
       zen review resume <number> to open  |  zen review <number> to create

2 Pending PR Reviews — app
Authors: alice bob charlie dave
═══════════════════════════════════════════════════════════════

  PR      Author                Title                                       Link
  ──────  ────────────────────  ──────────────────────────────────────────  ────────────────────────
  #1042   alice                 api: Add pagination to ListUsers endpoi...  https://github.com/acme/app/pull/1042
  #1038   bob                   fix(auth): Handle expired refresh tokens    https://github.com/acme/app/pull/1038
```

## Review a PR

`zen review 42` fetches the PR branch, creates a worktree, injects `CLAUDE.local.md`, installs the `/review-pr` slash command, and opens a terminal tab with Claude. When `--repo` is omitted, zen auto-detects by querying GitHub — if the PR number exists in multiple configured repos, it prefers the one where you're a requested reviewer or asks you to choose.

```bash
zen review 42                    # create worktree + open terminal tab
zen review 42 --repo other       # specify repo explicitly
zen review 42 --no-terminal      # create worktree only, print command
zen review 42 --model opus       # pick model (agent-specific, e.g. opus or gpt-5-codex)
zen review 42 --agent codex      # use Codex for this review (overrides config)
zen review resume 42             # open existing worktree in new terminal tab
zen review resume 42 --list      # list available sessions
zen review resume 42 --session 2 # resume specific session
zen review delete 42             # remove a PR review worktree (with confirmation)
```

If the worktree already exists, zen catches it up to the current PR head and then resumes. It will not merge over local edits or a live agent. If the author force-pushed, you are asked before the checkout is reset. `zen review resume` offers to create the worktree if it is missing.

## Work on a feature

Same isolation model, your own branches. `zen work new` and `zen work resume` open the worktree in a new terminal tab by default; pass `--no-terminal` to skip.

```bash
zen work                                       # list feature worktrees
zen work new <repo> <branch>                   # create new feature worktree
zen work new app my-feature "initial prompt"   # with Claude prompt
zen work new app my-feature --context-file handoff.md  # long prompt, read from a file
zen work new app my-feature --model opus       # pick Claude model
zen work resume <name>                         # resume a feature session in new tab
zen work resume <name> --model opus            # resume with a specific model
zen work delete <name>                         # delete worktree (cleans agent sessions too, unless kept)
```

Feature branches are prefixed by `branch_prefix` from config — see [docs/configuration.md](docs/configuration.md).

`--context-file` (up to 100 KiB) copies the file into the worktree as `.zen/INITIAL_PROMPT.md` (excluded from git), and the agent reads its first prompt from there. Use it for anything longer than a line or two: a prompt given as an argument goes on the command line that opens the terminal, and tmux refuses commands longer than about 16 KB.

### Split work out of a Claude session

When a long session turns up a piece of work that deserves its own branch, type `/zen-import` in it:

```bash
/zen-import                                    # Claude works out the sub-task, repo and branch
/zen-import chatgpt-logging infra              # name the branch and repo
/zen-import the token refresh fix              # say which piece of work to split out
```

Claude writes a hand-off for just that sub-task to `~/.zen/handoffs/<repo>-<branch>.md`: the goal, what's confirmed and what's inferred, where things live, the remaining steps and the ground rules. It shows you the hand-off, and once you agree, runs `zen work new --context-file` so a new session starts from it in its own worktree, branch and terminal tab. The new session gets only the hand-off, not the conversation, and the original session carries on with everything else.

`zen setup` installs `/zen-import` with the other Claude prompts if you say yes. If you already have zen's `/review-pr` there, zen also adds `/zen-import` (and only that) when the daemon starts and on `zen work` and `zen work new`. It is Claude-only. zen never overwrites a command that's already there, so to pick up a newer version, delete `~/.claude/commands/zen-import.md` and run `zen work`.

Every delete and cleanup path retains worktrees with local changes or a running
agent. The delete commands' `--force` flag skips confirmation; it does not
override those safety checks. The daemon's merged-review cleanup also keeps a
review worktree that has commits its PR never had.

## Where am I?

Different lenses on what you're doing across worktrees.

### `zen who-am-i` — your work summary

```bash
zen who-am-i                         # all repos, last 7 days
zen who-am-i -r app -p 30d           # specific repo, last 30 days
zen who-am-i --merged                # only merged & deployed PRs with descriptions
zen who-am-i --merged -r app -p 7d   # merged PRs in app, last 7 days
```

Three sections: **Merged & Deployed**, **In Progress**, **PR Reviews**. Period formats: `1d`, `7d`, `30d`, `2w`, `1m`. Also exposed via MCP as `zen_who_am_i`.

### `zen status` — overview of all active work

```bash
zen status                       # alias: zen dashboard
```

Worktree counts, PR reviews (with remote state and cleanup ETA), feature work, and daemon state.

### `zen board` — live PR board

```bash
zen board                        # interactive, auto-refreshes every 30s
```

Two live tables:

- **My Pull Requests** — grouped by status (ready to merge, failing CI, changes requested, in review, in flight, draft). PRs stacked on one of your other open PRs (same repo, base branch = another PR's head branch) are shown together with a `|----` marker instead of being scattered by status.
- **Needs Your Review** — across all configured repos, unlike `zen inbox` not filtered by the `authors` config, so nothing slips through. Sorted into three tiers: PRs from someone in your `authors` config, then PRs touching a `watch_paths` entry, then everyone else — newest first within each tier.

Keys: `tab` switches tables, `enter`/`o` opens the selected PR in your browser, `v` starts/resumes a review for the selected row (same as `zen review <number>`), `s` shows/hides the first 20 lines of the selected PR's description (fetched on demand), `r` refreshes now, `q` quits.

### `zen reviews` — your recent reviews

```bash
zen reviews                      # PR reviews from past 7 days
zen reviews --days 30            # past 30 days
```

### `zen search` — find a worktree

```bash
zen search 42                    # by PR number
zen search oidc                  # by branch/name
zen search --type pr <term>      # filter: pr, feature
```

### `zen agent status` — Claude sessions

```bash
zen agent status                 # all worktrees
zen agent status --running       # only running sessions
zen agent status --full          # full token usage scan (slower)
```

Session ID, model, token usage, and last activity per worktree.

## How it works

```
  GitHub ──── zen watch ──── Worktrees Ready ──── You Review ──────── Cleanup
   PRs         (daemon)       (silent prep)       (zen review resume)  (automatic)
```

Two loops keep zen useful.

The **automated loop** is the daemon. It polls GitHub and notifies you of new review requests. Worktrees for `authors:` are created silently, with context already injected, and existing review checkouts fast-forward when the PR head moves. Local edits and live agents are left alone; a force-push waits for `zen review`, which asks before resetting. After a successful catch-up you get a quieter “PR #N updated”. A review worktree is removed once its PR has been merged for `cleanup_after_merge` (1h by default); work streams never are. The daemon never opens terminal tabs.

The **manual loop** is yours: check what needs your attention, open a worktree in a new tab with Claude, do the work.

```bash
zen watch start                  # start background daemon
zen watch stop                   # stop daemon
zen watch status                 # show daemon status + last check
zen watch logs                   # tail daemon log output
zen watch logs search 42         # search logs for a PR, worktree, or keyword
```

### Slack task watcher (opt-in)

React to a Slack message with `:claudecode:` (or whatever emoji you configure) and the daemon picks it up: acks in-thread, creates a feature worktree seeded with the discussion as the initial prompt, and opens it in a terminal tab right away — unlike the PR-review flow, which only prepares worktrees silently. When that session goes idle, you get a Slack DM back with a resume command and a link to the thread. Off by default; see [docs/configuration.md](docs/configuration.md#slack-task-watcher) for setup (a Slack token with a handful of scopes, via `ZEN_SLACK_TOKEN`).

Manual cleanup, in case you want it. The daemon removes merged PR reviews on its own, an hour or so after merge by default. `zen cleanup` also covers work streams, and the daemon never runs it:

```bash
zen cleanup                      # find stale worktrees, work streams included
zen cleanup --days 14            # custom age threshold
zen cleanup --delete             # interactive deletion
```

Daemon internals are in [docs/architecture.md](docs/architecture.md). After installing a new zen, restart `zen watch` so the new binary is what polls GitHub — existing worktrees are not rebuilt. See [docs/configuration.md](docs/configuration.md#upgrading).

## Configuration

Minimal `~/.zen/config.yaml`:

```yaml
repos:
  app:
    full_name: octo-sts/app
    base_path: ~/git/repo-octo-sts-app

authors:
  - mattmoor
  - wlynch
```

`zen setup` walks you through this interactively, or writes it [unattended](docs/configuration.md#unattended-install) from flags or a file. The daemon hot-reloads config on every poll tick — no restart needed.

### Claude or Codex

By default zen drives [Claude Code](https://docs.anthropic.com/en/docs/claude-code). Set `agent: codex` in config (or pass `--agent codex` to `zen review`/`zen work`) to use OpenAI's [Codex CLI](https://developers.openai.com/codex/cli) instead. zen adapts the launch/resume commands, the injected context file (`CLAUDE.local.md` vs `AGENTS.md`), where slash-command prompts are installed, and how it discovers sessions and token usage. See [docs/configuration.md](docs/configuration.md#agent).

#### Switch agents mid-task (session migration)

Started a review with one agent and want to continue with the other? Resume with the other agent and zen offers to carry the session over:

```bash
zen review resume 42 --agent codex     # started with Claude? zen offers to migrate
zen work resume my-feature --agent claude --migrate   # skip the prompt
```

When the selected agent has no session for the worktree but the other agent does, zen migrates the most recent one and resumes it:

- **Claude → Codex** uses Codex's own importer (driven over `codex app-server`), so the thread is a first-class Codex session. Already-imported sessions are detected via Codex's import ledger and resumed directly. Codex only detects recent sessions (last 30 days, ~50 most recent).
- **Codex → Claude** translates the rollout into a Claude session file: text and shell commands carry over (shell calls become `Bash` tool history, other tools become annotated text); Codex's encrypted reasoning cannot be migrated. The session opens with a note that it was migrated.

Both directions are lossy where the agents' formats don't overlap — treat the migrated session as carried-over context, not a bit-perfect transcript. Full mechanics in [docs/session-migration.md](docs/session-migration.md).

### Agent stacks

To start each session through an agent stack (an executable launcher that brings its own harness and plugins), set `stack` / `review_stack` in config or pass `--stack` to `zen review` and `zen work`. They can differ per repo and between reviews and feature work. See [docs/configuration.md](docs/configuration.md#agent-stacks).

Full reference (poll intervals, terminal selection, branch prefix, multi-repo disambiguation, state file paths) in [docs/configuration.md](docs/configuration.md).

## MCP server

```
zen mcp serve
```

Speaks Model Context Protocol over stdio so a running Claude session can call zen tools directly: list worktrees, check inbox, fetch PR details, open reviews. Register once:

```
claude mcp add --scope user zen -- zen mcp serve
```

Tool inventory and usage in [docs/mcp.md](docs/mcp.md).

## Context injection

The daemon writes a `CLAUDE.local.md` file into each PR worktree with the PR title, author, changed files, and review instructions. The repo's own `CLAUDE.md` is never touched — there's no risk of accidental commits. When the PR head moves, the daemon (and `zen review` on an existing directory) rewrite that context automatically. `zen context inject` remains the manual escape hatch:

```
zen context inject <path> --pr 42 --repo app
```

## Prerequisites

| Requirement | Why |
|-------------|-----|
| **macOS or Linux** | On macOS, iTerm2/Ghostty/Terminal.app tab management and notifications use AppleScript; on Linux, use kitty or tmux for sessions and `notify-send` (libnotify) for notifications |
| **Git** | Worktree creation, fetching PR branches, cleanup |
| **[GitHub CLI](https://cli.github.com/) (`gh`)** | Authentication and GitHub API access — must be logged in (`gh auth login`) |
| **[iTerm2](https://iterm2.com/)**, **[Ghostty](https://ghostty.io/)**, **[kitty](https://sw.kovidgoyal.net/kitty/)**, **Terminal.app**, or **[tmux](https://github.com/tmux/tmux)** | Opens review/work sessions in new tabs (iTerm2/Ghostty/Terminal.app), OS windows (kitty) or tmux windows (tmux, the default inside a tmux session, for example on a remote workstation). Set `terminal: macos` for the built-in macOS Terminal. Set `terminal: agent-deck` to open sessions in [agent-deck](https://github.com/asheshgoplani/agent-deck) instead. Ghostty and Terminal.app need accessibility permissions for tab creation and fall back to new windows otherwise (see [docs/configuration.md](docs/configuration.md#terminal)) |
| **[Claude Code](https://docs.anthropic.com/en/docs/claude-code) (`claude`) or [Codex](https://developers.openai.com/codex/cli) (`codex`)** | AI-assisted PR reviews and coding sessions — pick one with `agent:` in config (see [Configuration](#configuration)) |
| **Go 1.27+** | Building from source — or `flox activate` for a pinned toolchain (see [Building](#building)) |
| **[Flox](https://flox.dev)** (optional) | Reproducible local env: `flox activate` then `make build`, or `flox build zen` for a hermetic binary |

## Building

```
flox activate    # optional: pinned Go 1.27.3, git, gh, make
make build
```

`flox build zen` is the same Nix expression the flake uses, built against the Flox catalog (`./result-zen/bin/zen`). It does not put `zen` on PATH; that is still `mv zen ~/bin` or [Install with Nix](#install-with-nix).

### Install with Nix

For people who already use [Nix](https://nixos.org): a flake in this repo builds `zen` for Linux and macOS (`packages.default`, with `git`/`gh` wrapped in). This is an alternative to `mv zen ~/bin`, not a required dependency. `zen setup` still writes `~/.zen/config.yaml`.

**NixOS or nix-darwin** (`environment.systemPackages`):

```nix
# flake.nix
inputs.zen.url = "github:mgreau/zen";

# configuration.nix / darwin/packages.nix
environment.systemPackages = [
  inputs.zen.packages.${pkgs.system}.default
];
```

**home-manager:** `home.packages = [ inputs.zen.packages.${pkgs.system}.default ];`

To provision the config as well, have your activation run `zen setup --config-file <file> --force` (or link the file in with `home.file`). The managed file is the source of truth: without `--force`, setup exits 1 every time that file changes, and with it, edits made to `~/.zen/config.yaml` by hand are replaced. See [unattended install](docs/configuration.md#unattended-install).

**Any Nix install:**

```bash
nix profile install github:mgreau/zen
# or one-off: nix run github:mgreau/zen -- version
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for testing and architecture pointers.

## Why "zen"?

I was watching *The Last Dance* when naming this tool. Phil Jackson — the "Zen Master" — and his coaching philosophy resonated: orchestrate the system, trust the players, stay calm while everything moves around you. That's what this tool does: silently prepares worktrees, injects context, cleans up after itself, and lets you focus on the actual review when you're ready.
