# ProjEngine

**Project work in Markdown. A live view in your browser.**

ProjEngine is a self-hosted project dashboard for humans and AI agents. Keep
tasks, rules, and handoffs in a Git repository; get a live task board, workflow
diagram, project overview, and guidance editor on top of those same files.

Built with **Go**, [PubEngine](https://github.com/eringen/pubengine), and
[TalkDOM](https://github.com/eringen/talkdom). MIT licensed. No frontend build
step or separate task database.

![ProjEngine task board with fictional example projects](docs/task-board.png)

## Start in a minute

You need **Go 1.26+** and **Git**. Run from the repository root:

```sh
git clone https://github.com/eringen/projengine.git
cd projengine
go run ./cmd/projengine
```

Open **[localhost:8092](http://localhost:8092)**. The default workspace contains
six fictional tasks so you can explore every stage immediately. The app binds
to loopback, and the Markdown editor starts disabled.

To build an executable instead:

```sh
make build
./bin/projengine
```

HTML, CSS, JavaScript, and icons are embedded. Node.js is only needed for browser
tests. Python 3.9+ is only needed for the optional workspace/setup helpers and
Git sync service. Linux and macOS are supported; the file locks use Unix APIs.

## What you get

- **A live task board:** inbox → ready → active → done, with search and filters
  for project, owner, and status.
- **Project and activity views:** progress by project, recent task commits, and
  readable handoffs.
- **An interactive workflow diagram:** live counts, stage links, and the
  Markdown guides behind the process.
- **Human guidance editing:** preferences, rules, and workflows with previews,
  private backups, and stale-draft protection.
- **Read-only records:** tasks, handoffs, history, and system notes stay separate
  from editable instructions.
- **Selectable colour themes:** switch between `Default` (dark/gold), `Nord`,
  `Solarized Light`, and `Adwaita` from the top bar on dashboard and admin
  pages. The chosen theme is stored per browser in `localStorage`
  (`projengine-theme`) and applied before first paint; when browser storage is
  disabled or unavailable, switching still works for the current page load and
  falls back to `Default` on reload.
- **Optional published views:** read tasks directly from your local Git server,
  even while agents hold the workspace lock. A separate guarded sync service
  keeps the working checkout up to date when it is safe.

## How it works

```mermaid
flowchart LR
    H[Humans and agents] --> M[Markdown workspace]
    M --> G[Go snapshot reader]
    G --> P[PubEngine views and Markdown]
    P --> T[TalkDOM live task board]
    T -->|explicit guidance saves| M
    R[Local bare Git server] -->|optional published snapshot| G
    R -->|post-receive notification| S[Guarded sync service]
    S -->|clean fast-forward under locks| M
```

**Files are the source of truth.** The server scans the task folders every
second, including uncommitted local edits. A task's folder determines its
status. Its `system` field determines its project, and `owner` records who has
claimed it. Git task history refreshes every ten seconds. With
`-published-repo`, the reader instead checks the published branch every second,
loads tasks and history from the same immutable commit, and caches unchanged
commits. The board then shows pushed changes, excluding uncommitted drafts.

**The browser follows the files.** TalkDOM requests a server-rendered fragment
every second and uses keyed DOM morphing to preserve the page and focused
filters. Local edits normally appear within one or two seconds. The previous
readable snapshot remains visible during a source outage, with a warning.

**Markdown remains portable.** You can edit tasks in any text editor, use the
included Python helper, or let an authorized agent maintain them. PubEngine
provides the web server, Markdown rendering, admin sessions, and CSRF handling.
Its internal SQLite store is in-memory; project data stays in files and Git.

ProjEngine does not run agents, deploy projects, infer whether an agent process
is healthy, or certify that a completed task's evidence is true. It makes the
recorded work visible.

<details>
<summary>See the workflow view</summary>

![Workflow diagram with live stage counts and links to Markdown guidance](docs/workflow.png)

</details>

## Make it your workspace

Create a clean starter with guidance and empty task folders:

```sh
python3 scripts/init-workspace.py ../my-workspace
git -C ../my-workspace init -b main
git -C ../my-workspace add .
git -C ../my-workspace commit -m "start workspace"
go run ./cmd/projengine -workspace ../my-workspace -workspace-name "My team"
```

Pass `--demo` to the initializer to include the fictional tasks and reference
notes. It refuses to overwrite an existing directory. Review `preferences.md`
and `AGENTS.md` before using the workspace with an agent.

```text
my-workspace/
├── README.md                 # workspace purpose
├── START_HERE.md             # entry point for contributors
├── AGENTS.md                 # shared rules
├── preferences.md           # human working preferences
├── tasks/
│   ├── inbox/                # requests to clarify
│   ├── ready/                # scoped, unclaimed work
│   ├── active/               # owned work in progress
│   └── done/                 # recorded results and evidence
├── workflows/               # capture, execute, verify
├── runbooks/git-sync.md      # review and sync process
├── templates/task.md        # task format
└── tools/tasks.py            # local queue helper
```

Optional `history/`, `handoffs/`, and `systems/` folders hold reference records.
The starter uses no specific agent, chat platform, account, or server.

### A task is one Markdown file

For example, `tasks/ready/improve-search.md`:

```markdown
---
id: "improve-search"
title: "Improve documentation search"
area: "product"
system: "docs-portal"
owner: ""
created: "2026-01-01"
updated: "2026-01-01"
---

## Outcome
Readers can find a guide by title.

## Context
The current navigation is hard to scan.

## Scope
The documentation portal only.

## Approach
Add title search and keyboard navigation.

## Completion checks
Find a guide with the keyboard and open the correct result.

## Handoff
Ready for an owner.

## Result

## Evidence
```

Frontmatter deliberately uses **JSON-quoted strings**, a small subset of YAML;
it is not a general YAML parser. All eight sections are required. The lowercase,
hyphenated ID must match the filename. Dates use `YYYY-MM-DD`.

From inside your workspace:

```sh
python3 tools/tasks.py status
python3 tools/tasks.py new improve-search --title "Improve search" --area product --system docs-portal
# Fill the task's outcome, approach, and completion checks.
python3 tools/tasks.py move improve-search ready
python3 tools/tasks.py move improve-search active --owner alex
# Do the work; fill Result and Evidence.
python3 tools/tasks.py move improve-search done --owner alex
python3 tools/tasks.py check
```

The helper validates structure, ownership, and required completion fields. It
does not create commits or execute work. Review and commit changes normally.
Moving a done task back to inbox reopens it.

## Edit instructions in the browser

Provision random credentials outside Git, then enable the editor:

```sh
python3 scripts/init-admin.py
go run ./cmd/projengine -workspace ../my-workspace \
  -admin-password-file "$HOME/.config/projengine/admin-password" \
  -session-secret-file "$HOME/.config/projengine/session-secret"
```

Read your password locally with `cat ~/.config/projengine/admin-password`, then
open **Instructions**. The initializer preserves existing secrets and never
prints them. Without both secret-file flags, administration remains disabled.

The editor exposes nine canonical guidance files: `README.md`, `START_HERE.md`,
`AGENTS.md`, `preferences.md`, the three workflow guides, `runbooks/git-sync.md`,
and `templates/task.md`. Everything else is a read-only record. Unknown files
default to read-only; the policy is in
[`document_roles.go`](internal/workspace/document_roles.go).
Existing workspaces can add a root-level guide with
`-extra-guidance TEAM_RULES.md` (repeatable). Nested record paths are not allowed;
all normal tracked-file, symlink, revision, and backup checks still apply.

Only existing Git-tracked Markdown files can be opened. Explicit saves check
workspace/queue locks and the file's SHA256 revision, write a private backup,
and replace the file atomically. A conflicting save preserves your draft.
Backups live in `~/.local/state/projengine/backups/` and do not expire
automatically. Saves remain local edits for normal Git review and sync.

## Follow Git pushes

For a workspace hosted on a **local bare Git server**, the optional
[`deploy/`](deploy/README.md) tools install a `post-receive` notification hook
and generate systemd user units for your actual paths and branch.

To keep the board current during long-running jobs, start ProjEngine with:

```sh
./bin/projengine -workspace "$HOME/projects/workspace" \
  -published-repo "$HOME/git/workspace.git" -published-branch main
```

The board, task details, project counts, workflow counts, and activity read the
published branch directly. They normally update within one or two seconds of a
push, independently of writer locks, local drafts, or checkout synchronization.
The source label says **Published tasks**. If the source becomes unreadable,
the last successful snapshot stays visible with an outage warning.

The editor and its read-only Agent records collection still use `-workspace`.
They include local drafts and may lag behind the published board; the editor
explains this distinction. Saves retain both writer locks and revision checks.

The separate sync service fast-forwards only a clean checkout while holding
workspace and queue locks. It preserves local edits and diverged history.
Notifications arriving during a sync remain queued; a five-second timer retries
blocked pulls. Without `-published-repo`, the board continues following local
files and displays **Updates waiting** when checkout synchronization is delayed.

This is independent of where ProjEngine's own source is hosted. Hosted services
such as GitHub do not run this local hook; pull those workspaces through your
existing workflow or arrange a separate, reviewed synchronization mechanism.

## Configuration

| Flag | Default | Purpose |
| --- | --- | --- |
| `-workspace` | `./examples/workspace` | Markdown workspace path |
| `-published-repo` | disabled | Local bare Git source for published task views |
| `-published-branch` | `main` | Branch in the published repository |
| `-workspace-name` | `Workspace` | Label shown in the website |
| `-listen` | `127.0.0.1:8092` | Explicit loopback or private address |
| `-hosts` | `localhost,127.0.0.1` | Allowed HTTP hostnames; listen IP is also allowed |
| `-public-origin` | disabled | Explicit HTTPS origin for a private TLS proxy; secure admin cookies |
| `-admin-password-file` | disabled | Private admin password file |
| `-session-secret-file` | disabled | Separate private session-signing secret |
| `-backup-dir` | `~/.local/state/projengine/backups` | Backups outside the workspace |
| `-workspace-lock` | `~/.local/state/projengine/workspace.lock` | Shared writer lock |
| `-queue-lock` | `<workspace>/.projengine.lock` | Existing queue-helper lock path |
| `-extra-guidance` | none | Additional root-level guidance filename; repeatable |
| `-sync-status-file` | disabled | Health file from the optional sync service |
| `-version` | — | Print the version and exit |

Use a distinct state directory and lock when running multiple workspaces.
When adopting an existing workspace, point `-queue-lock` and the sync service's
`--queue-lock` at its current queue lock so existing writers keep coordinating.

The dashboard and JSON API are readable by permitted network clients; only the
Markdown administration area requires a login. The base configuration is for
localhost or a trusted private network. It rejects public/wildcard listen
addresses and unexpected Host headers. For a trusted private TLS proxy, include
its hostname in `-hosts` and set `-public-origin https://projects.example.test`.
Admin links on other allowed hosts redirect to that HTTPS origin, and session
and CSRF cookies use Secure. Forwarded headers cannot change the trusted origin.
The proxy must enforce private access; this option does not authenticate the
dashboard. See [SECURITY.md](SECURITY.md) and the [deployment guide](deploy/README.md).

## Development

```sh
make check                 # Go race tests, vet, and Python integration tests
make build                 # native executable
make linux                 # Linux amd64 executable without CGO
npm ci                     # Node 24.15+; browser tests only
make browser               # uses installed Google Chrome
```

Set `PLAYWRIGHT_CHROME` to a Chrome/Chromium executable if needed. Tests use
temporary workspaces and Git repositories. They cover live task changes,
authentication, file confinement, conflicts, read-only records, push syncing,
preserved drafts, and recovery without a page reload.

See [CONTRIBUTING.md](CONTRIBUTING.md) for the project layout and contribution
workflow, and [CHANGELOG.md](CHANGELOG.md) for the initial feature set.

## HTTP interface

| Endpoint | Purpose |
| --- | --- |
| `/` | Overview; `?view=board`, `projects`, `activity`, or `workflow` |
| `/api/view/` | TalkDOM HTML fragment with the current filters |
| `/api/snapshot/` | Task data, commits, warnings, and source/sync status |
| `/healthz/` | 200 when the task source is readable; otherwise 503 |
| `/admin/` | Guidance editor and read-only records after login |
| `/admin/raw/` | Authenticated Markdown source |

The snapshot API contains task Markdown. Health checks report source
availability. `source` is `workspace` or `published`; `publishedCommit` identifies
the immutable commit behind a published view. `syncState` describes updates to
the displayed task source. In published mode, `checkoutSyncState` separately
reports the guarded working-copy sync, which can be busy while the board is current.

## License

[MIT](LICENSE). PubEngine and TalkDOM are also MIT licensed; dependencies retain
their own licenses. ProjEngine ships a generic starter workspace containing only
fictional examples.
