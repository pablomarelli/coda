# coda

Issue-driven TUI and CLI command center for coding agents running in [Rex](https://www.superlogical.com/rex). Inspired by [Alto](https://www.usealto.dev/), built around a pluggable `Tracker` interface supporting Jira (`twg`), Linear (GraphQL), and local (`LOCAL-N`) tickets.

## Requirements

- [Rex](https://www.superlogical.com/rex) CLI (`rex`)
- `twg` authenticated for Jira (`twg auth profile list`), or `LINEAR_API_KEY` for Linear, or `"tracker": "local"` for local-only use
- `git` and `gh` (GitHub CLI)
- Coding agent CLI (`opencode` by default, or `claude` via config)

## Install / Run

```sh
go build -o ~/.local/bin/coda ./cmd/coda
coda
```

On first launch, `coda` creates `~/.config/coda/config.json`.

## Config (`~/.config/coda/config.json`)

```json
{
  "tracker": "jira-twg",
  "jira": {
    "jql": "assignee = currentUser() AND statusCategory != Done ORDER BY updated DESC",
    "done_jql": "assignee = currentUser() AND statusCategory = Done AND updated >= -14d ORDER BY updated DESC",
    "limit": 50,
    "status_names": {
      "in_progress": ["In Progress", "Doing"],
      "in_review": ["Code Review", "In Review", "Review", "QA", "Deployment Ready"],
      "done": ["Done", "Closed", "Resolved"]
    }
  },
  "linear": {
    "api_key_env": "LINEAR_API_KEY",
    "team": ""
  },
  "agent": {
    "command": "opencode",
    "args": ["--prompt", "{{prompt}}"]
  },
  "worktrees_dir": "~/.local/share/coda/worktrees",
  "repos_dir": "~/projects",
  "projects": {
    "ENG": {
      "repo": "~/projects/my-service",
      "rex_session": "my-service",
      "base_branch": "",
      "setup_cmd": ""
    }
  }
}
```

Notes:
- **Worktrees:** Absolute/tilde `worktrees_dir` (default `~/.local/share/coda/worktrees`) stores worktrees at `<worktrees_dir>/<repo>/<key>` so git repos stay free of untracked files. Before creating a new branch from a remote base (e.g. `origin/main`), `coda` runs a quick `git fetch`.
- **Fuzzy repo picker:** Set `repos_dir` (default `~/projects`) to the folder holding your git repositories. `coda` stops scanning at each repository root (`.git` directory) and skips nested folders and linked worktrees. Press `R` on any issue to pick a repo and launch without overwriting its project mapping.
- **Auto-refresh & pane matching:** Rex panes refresh every 4s and match tickets by window/block label, worktree path, git branch, or linked PR branch; remote tracker issues and PRs refresh every 60s.
- **Setup command:** Set per-project `setup_cmd` (e.g. `npm ci` or `uv sync`) to run inside newly created worktrees before launching the agent.
- **Linear:** Set `"tracker": "linear"` and export `LINEAR_API_KEY` (or set `linear.api_key`).
- **Claude Code:** Set `"agent": {"command": "claude", "args": ["{{prompt}}"]}`.
- **Unmapped projects & untagged `LOCAL` tickets:** Launching opens the fuzzy repo picker inline. Project mappings save to `config.json`; untagged `LOCAL` tickets accept either an existing project key (retagging the ticket) or a repo path saved only on that ticket.

## TUI Keybindings

| Key | Issues (`1`) | Sessions (`2`) | Activity (`3`) |
| --- | --- | --- | --- |
| `j`/`k`, `↑`/`↓`, `g`/`G` | Move cursor | Move cursor | Move cursor |
| `h`/`l`, `←`/`→` | Filter by project | Filter by Rex session | - |
| `Enter` | Focus existing Rex pane or create worktree + move to In Progress + launch agent | Jump to Rex pane | Focus pane or open issue detail |
| `R` | Fuzzy-pick a git repo and launch | - | - |
| `v` | Open full issue detail view (description, subtasks, comments) | - | Open issue detail |
| `S` / `b` | Launch agent in a Rex split / background tab | - | - |
| `n` | Create local ticket (`LOCAL-N`, optional `PROJECT: Title`) | - | - |
| `e` | Edit selected local ticket in `$EDITOR` | - | - |
| `p` | Retag selected local ticket's project | - | - |
| `d` | Delete selected local ticket (confirmed) | - | - |
| `Space` | Expand/collapse subtasks | - | - |
| `t` | Pick status transition | - | - |
| `c` | Clean up (close pane, remove worktree/branch, mark Done) | - | - |
| `D` | Toggle recently Done issues | - | - |
| `s` / `a` / `x` | - | Cycle grouping / agents-only / close pane | - |
| `o` / `O` | Open remote issue / linked PR | Open linked issue / PR | - |
| `/` | Live search filter | Live search filter | Live search filter |
| `r` | Refresh all | Refresh all | Refresh all |
| `1` / `2` / `3` / `Tab` | Switch views | Switch views | Switch views |
| `q` | Quit | Quit | Quit |

## CLI (for scripts & agents)

All commands accept `--config <PATH>` and `--json`.

```sh
coda ls [--project KEY] [--local] [--done] [--q TEXT] [--json]
coda show <KEY> [--json]
coda add [-p PROJECT] [-d DESC | --desc-file PATH|-] [--repo PATH] "<TITLE>"
coda edit <KEY> [--title TEXT] [--desc TEXT | --desc-file PATH|-] [-p PROJECT] [--repo PATH]
coda status <KEY> [STATUS | todo | in_progress | in_review | done]
coda rm <LOCAL-KEY>
coda launch <KEY> [--mode tab|split|bg] [--repo PATH]
coda cleanup <KEY>
coda sessions [--agents] [--session LABEL] [--json]
coda log [--limit N] [--json]
coda config [set-project <KEY> --repo <PATH> [--session NAME] [--base BRANCH] [--setup CMD] | rm-project <KEY>]
```
