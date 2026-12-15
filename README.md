# ProjEngine

**Project work in Markdown. A live view in your browser.**

ProjEngine is a self-hosted project dashboard for humans and AI agents. Keep
tasks, rules, and handoffs in a Git repository; get a live task board, workflow
diagram, project overview, and guidance editor on top of those same files.

Built with **Go**, [PubEngine](https://github.com/eringen/pubengine), and
[TalkDOM](https://github.com/eringen/talkdom). MIT licensed. No frontend build
step or separate task database.

![ProjEngine task board with fictional example projects](docs/task-board.png)

[See the mobile board in Adwaita](docs/mobile-board.png)

## Start in a minute

You need **Go 1.26+** and **Git**. Run from the repository root:

```sh
git clone https://github.com/eringen/projengine.git
cd projengine
python3 scripts/init-admin.py
go run ./cmd/projengine \
  -admin-password-file "$HOME/.config/projengine/admin-password" \
  -session-secret-file "$HOME/.config/projengine/session-secret"
```

Read your bootstrap admin password with `cat ~/.config/projengine/admin-password`,
then open **[localhost:8092](http://localhost:8092)** and sign in as `admin`.
The default workspace contains six fictional tasks so you can explore every
stage immediately. The app binds to loopback, stores accounts and teams in a
private SQLite database outside Git (`~/.local/state/projengine/auth.db`), and
requires sign-in for all workspace views.

To build an executable instead:

```sh
make build
./bin/projengine \
  -admin-password-file "$HOME/.config/projengine/admin-password" \
  -session-secret-file "$HOME/.config/projengine/session-secret"
```

After the first admin is provisioned in `-auth-db`, subsequent restarts can
omit `-admin-password-file` if desired (new accounts and teams are managed from
**Teams & users**). Pass `-admin-user` to customize the bootstrap username.

HTML, CSS, JavaScript, and icons are embedded. Node.js is only needed for browser
tests. Python 3.9+ is only needed for the optional workspace/setup helpers and
Git sync service. Linux and macOS are supported; the file locks use Unix APIs.

## What you get

- **Authenticated access & team permissions:** sign-in is required even to view
  the board. Administrators manage local accounts, create teams, assign
  per-project `view`, `edit`, and `move` grants (unioned across multiple teams),
  and grant or revoke human-guidance editing per user with immediate effect.
- **Live, editable task board:** inbox → ready → active → done, with search and
  filters, in-browser task creation (auto-generating unique collision-resistant
  `tsk-...` IDs), structured Markdown editing, and drag-and-drop plus
  keyboard/mobile card moves validated against the same workflow rules as the
  CLI helper. Switching between Board and List keeps the status filter.
  Narrow boards put the matching stage first. On phones, **Group, sort &
  filter** reveals the extra List options.
- **Ready to start** (`/?view=board&claimable=1`) lists tasks you can claim
  in one click. It checks move access, writable storage and the project's
  active claim before applying filters. **All Ready** (`?view=board&state=ready`)
  also shows unavailable tasks and the reason each must wait.
- **Instant WebSocket updates:** TalkDOM WebSockets and keyed DOM morphs update
  the writer immediately after a confirmed save and notify authorized viewers
  without idle browser polling, while keeping open dialogs, filters, drags, and
  unsaved drafts intact (with automatic fallback polling during outages).
- **[Follow projects and assignees](docs/following.md)** from a task or
  filtered heading. A private live feed shows matching tasks once, with
  unread counts. An optional workspace directory groups related systems
  and recognizes recurring owners without changing task files.
- **Project and activity views** show progress, a permission-filtered ledger,
  CSV export, claim timelines and linked deliverables.
- **An interactive workflow diagram:** live counts, stage links, and the
  Markdown guides behind the process. In a narrow panel the four stages
  stack vertically so each link and count stays readable.
- **Human guidance editing:** preferences, rules, and workflows with previews,
  private backups, and stale-draft protection.
- **Read-only records:** tasks, handoffs, history, and system notes stay separate
  from editable instructions.
- **Selectable colour themes:** switch between `Default` (dark/gold), `Nord`,
  `Solarized Light`, and `Adwaita` from the top bar on login, dashboard, and
  admin pages. The chosen theme is stored per browser in `localStorage`
  (`projengine-theme`) and applied before first paint; when browser storage is
  disabled or unavailable, switching still works for the current page load and
  falls back to `Default` on reload.
- **Published views and signed task saves:** read tasks directly from
  your local Git server even while agents hold the workspace lock. Choose explicit publication, external Git pushes or automatic signed
  publication of each task save.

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
status. Its `system` field selects the exact work area, and `owner` records who has
claimed it. Git task history refreshes every ten seconds. With
`-published-repo`, the reader instead checks the published branch every second,
loads tasks and history from the same immutable commit, and caches unchanged
commits. The board then shows pushed changes, excluding uncommitted drafts.
The activity ledger reuses parsed history for one published commit and
applies the viewer's current permissions on every request. Views use the
watcher's latest checkout comparison. Writes recheck the Git references.

Browsers revalidate public images, fonts, scripts and styles using ETags.
An unchanged file returns HTTP 304 without a response body. Workspace pages
and API responses retain `Cache-Control: no-store`.

**The browser follows changes live.** An authenticated same-origin TalkDOM
WebSocket connection delivers scoped change notices whenever visible tasks or
permissions change, triggering a filtered `/api/view/` fetch and keyed DOM
morph that preserves open details, focused filters, drags, and unsaved drafts.
Browser polling is suspended while the socket is open and resumes automatically
as a fallback during outages. Local edits made in the browser refresh
immediately on confirmation without waiting for a scan timer. The previous
readable snapshot remains visible during a source outage, with a warning.

**Markdown remains portable.** You can edit tasks in any text editor, use the
included Python helper (which also auto-generates unique `tsk-...` IDs when an
ID is omitted), or let an authorized agent maintain them. Browser edits patch
only changed frontmatter fields and sections while preserving comments, extra
headings, and deliberate spacing. PubEngine provides the web server, Markdown
rendering, and CSRF handling; ProjEngine stores user accounts, Argon2id
password hashes, sessions, teams, and project grants in a private mode-`0600`
SQLite database outside the Git workspace. Task deletion stays out of scope,
matching the non-destructive workflow.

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

The seven required fields use **JSON-quoted strings**. Optional lists use
single-line JSON arrays of strings. The parser accepts this limited syntax. All eight sections are required. The lowercase,
hyphenated ID must match the filename. Dates use `YYYY-MM-DD`.

From inside your workspace:

```sh
python3 tools/tasks.py status
python3 tools/tasks.py new --title "Improve search" --area product --system docs-portal
# Or pass an explicit lowercase slug ID:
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

### Dependencies and manual waits

Open **Priority, links and waits** on a task to set optional fields. Existing
workspaces need no migration. Upgrade older readers and copy the updated
starter helper into your workspace before adding keys. Preserve any local
customizations such as your queue lock path.

| Field | Value |
| --- | --- |
| `priority` | `low`, `normal`, `high` or `urgent` |
| `mode` | `plan`, `execute` or `research`. This label grants no authority. |
| `tags` | A list of unique lowercase slugs |
| `parent` | A same-project task ID. A parent alone never blocks a claim. |
| `blocked_by` | A list of same-project task IDs that must be Done before claiming |
| `unblock_owner`, `unblock_action` | A local account username and the next action, up to 2,000 characters |
| `blocked_reason`, `blocked_since` | Optional context and start date (`YYYY-MM-DD`) for a manual wait |

**Attention** lists each waiting task once. **For you** uses your account
username, independent of the label of the person or process holding the claim.
A missing, disabled or out-of-scope assignee leaves the wait in project
Attention. Keep account names and wait text appropriate for everyone who can
read the project's Markdown. Clear a manual wait explicitly before claiming
or closing. This requires edit access.

If a prerequisite needs the project's only slot, its current owner or an admin
can choose **Return to Ready**. This releases the claim and keeps the wait.
With move and edit rights, **Return to Ready with handoff** bundles changes
into the same save. Reopening a prerequisite flags an already active task
without moving it or rewriting its file. Clear incoming and outgoing links
before changing projects. Parent and prerequisite links each reject cycles.

The starter helper accepts comma-separated lists and removes keys when given
an empty value. For example, in a copy of the fictional workspace, run

```sh
python3 tools/tasks.py set onboarding-guide --blocked-by search-shortcuts --priority high
python3 tools/tasks.py move onboarding-guide ready --owner alex
python3 tools/tasks.py set onboarding-guide --priority ''
python3 tools/tasks.py check
```

In published mode the board follows committed tasks. A claim checks both the
latest published prerequisites and local files while holding the writer locks.
A stale prerequisite returns HTTP 409 before saving. Automatic saves publish
only one task. Explicit publication checks the complete pending batch. Both
validate the candidate tree before committing. Direct Git pushes bypass web
checks. Run the helper before pushing, and review transitions separately since
a single checkout cannot establish which task entered Active most recently.

## Finding work

Press **⌘K** or **Ctrl+K** to open commands. Search by task title, ID,
abbreviation or project. Use the arrow keys and Enter to select a result.
Press **C** to create, **/** to search and **?** for help. Shortcuts pause
inside text fields and dialogs.

**Board** and **List** share the selected project, owner, state and search.
The heading, breadcrumb and browser tab identify the current filters. List
adds sort order, work mode, tag, blocked status and update dates. Group by
parent for expandable task trees. Filtering a parent out keeps matching
children visible. Subtask counts cover direct children across the visible
snapshot. Dates are calendar days in UTC because task metadata has no time
of day. Today, 3, 7 and 30 days include today. Custom bounds are inclusive.

**Attention** separates unscoped Inbox and stale work from requests for a
decision. Stale means over 7 days since an Active update or over 14 for
Inbox. Manual waits show their age when a start date exists.

Unread dots compare the task's state and revision to the last version you
opened, stored in the private auth database. Recent task IDs and the last
successful creation's project and area are local to this browser and account.
Drafts stay in memory unless you enable recovery on a trusted device.
Recovery stores unencrypted form fields in local storage for up to 24 hours,
scoped to the account, workspace and task version. Reopen the same form to
recover. Saving, cancelling, opting out or signing out clears saved drafts
for the relevant form or profile. Expired drafts are discarded on the next
visit. Treat browser storage and the private database as sensitive.

## Activity and deliverables

The **Ledger** combines recent first-parent Git task changes and private
SQLite events. Filter by project, actor, action or UTC date. Export CSV
includes all matching pages and records the export in the admin audit log.
The window covers up to 1,500 task commits and 10,000 recent audit entries.
The Git reader caps raw history at 8 MiB and blobs at 32 MiB. A warning
indicates missing Git history. In that case the export has only audit rows.
Git and web entries can describe different stages of the same save.

History checks the project in both revisions. Transfers across projects and
malformed snapshots are omitted. Project-restricted users see Git rows with
an anonymous Git actor and no commit IDs. Account and team events are
admin-only. **Timeline** shows 7 or 30 days of claims from recorded Git
transitions, grouped by owner or project. Claims may include idle time.
Changes between commits and claims outside the history window can be absent.

**Deliverables** collects references from Result, Evidence and Handoff.
Filter by project, task subtree and type. Open the source task for a rendered
preview. The shelf recognizes up to 100 references per section, including
HTTP links, pull requests, issues, Markdown paths and commit-like identifiers.
Only tracked, readable workspace documents get internal links. Authorized
readers also see unfiltered records under handoffs, systems and history.
Short hashes are text references and may be ambiguous.

## Reusable task templates

Put shared Markdown sections in `templates/tasks/<slug>.md`. Use standard
task headings, `{{date}}` and single-line named variables such as
`{{version}}`. The browser offers tracked templates to task creators across
projects. Keep them free of private project data. Each template is limited
to 64 KiB, with at most 100 templates and 1 MiB total in the browser.
Choose **New task**, select a template and apply it before saving. The
starter also supports the same release checklist from the command line.

```sh
python3 tools/tasks.py new --title "Release v2" --area code --system demo \
  --template release --var version=v2
```

Templates supply section content only. Scheduling stays external. Failed
task writes return `error`, `code`, `boundary`, `whoCanAct` and `nextStep`
in JSON. The starter helper writes validation errors to standard error.

## Optional agent access

Start with `-api-tokens` to enable **API tokens** at `/?view=keys`.
Tokens are disabled by default. Select one project, choose optional creation
and handoff access, then copy the token once into a secure store. Each
token expires in 30 days. Only its digest is stored. Revoke it from the
same page. Disabling its account or resetting the password removes tokens.

Use HTTPS on a private network. Send `Authorization: Bearer <token>` to
`/api/agent/` without cookies, Origin or query parameters. GET returns only
that project's tasks, availability and attention entries. POST accepts
a JSON object with `Content-Type: application/json`. Example requests follow.

```json
{"action":"create","title":"Check release notes","area":"docs","outcome":"Review the change list."}
```

```json
{"action":"handoff","id":"review","expected_state":"active","expected_revision":"<current task revision>","handoff":"Reviewed. Next, verify the examples."}
```

Handoff replaces that section. Read the current text and preserve what is
still relevant. Use headings of level three or deeper and omit HTML comments.
The owner needs current edit access for writes. Tokens cannot move tasks,
set owners or choose the actor. Audit rows record the token ID and account.
The workspace's existing publication mode still applies. Check `published`
and `publishFailed` on successful writes.

## Teams, permissions, and editing instructions

Provision bootstrap credentials outside Git, then start ProjEngine:

```sh
python3 scripts/init-admin.py
go run ./cmd/projengine -workspace ../my-workspace \
  -auth-db "$HOME/.local/state/projengine/auth.db" \
  -admin-password-file "$HOME/.config/projengine/admin-password" \
  -session-secret-file "$HOME/.config/projengine/session-secret"
```

Read your bootstrap password locally with `cat ~/.config/projengine/admin-password`,
sign in as `admin`, and open **Teams & users** to add accounts, create teams,
assign project grants (`view`, `edit`, `move`, or `*`), and toggle instruction
editing per user. The initializer preserves existing secrets and never prints
them. Permissions and revocations apply immediately on the next request and
close or revalidate live WebSocket sessions. Last-admin protection prevents
disabling, demoting, or deleting the final active administrator.

Task creation, edits, and card moves enforce the same transition rules and
single-active-per-`system` claim rule as `tools/tasks.py`, verify authorization
against stored and target projects inside writer/queue locks, compare both
expected column and SHA-256 revision (preventing same-day move conflicts), keep
private backups, and leave one file after every move. Only the current owner or
an admin can transfer or exit an `active` claim. If `tasks/` is mounted
read-only, task write controls and APIs are disabled automatically.

In `-published-repo` mode, **Publish changes** is restricted by project grants:
administrators may publish any pending `tasks/` changes, while non-admin users
may publish only when they are authorized for **every** pending task change in
the checkout (including both source and destination projects on transfers, and
owner/admin rules on active claims). Instruction-editing access does not grant
task publication. Pending counts, file paths, banners, and WebSocket publish
notices are filtered by each viewer's visible projects.

### Automatically sign and push web task changes

Set `-auto-publish-key /absolute/path/to/web-ed25519` together with
`-published-repo`. Use a dedicated Ed25519 signing key outside the workspace
with mode 0600 and a matching `.pub` file. The service needs Git with SSH
signing support, `ssh-keygen`, and write access to the checkout's Git metadata
and the local bare repository. Keep the key separate from SSH login keys.
For a new installation, generate it once as the service account.

```sh
mkdir -p -m 700 "$HOME/.config/projengine/signing"
ssh-keygen -t ed25519 -N '' -C 'ProjEngine task publication' -f "$HOME/.config/projengine/signing/web-ed25519"
```

An authorized create, edit or move verifies and pushes a signed commit before
the server confirms publication. The logged-in user is the author and
ProjEngine is the committer. Only that card's old and new paths are included.
Other drafts stay local. The API returns the published `commit` on success.
A signing or push problem leaves the save in the checkout with a
`publishWarning`. Review the pending tasks and use **Publish changes** to
retry the entire authorized batch. Resolve a diverged checkout, pre-existing
staged edits or unrecognized files through Git first. Guidance edits stay
local. Automatic publication is incompatible with `-disable-publish`.

The guidance editor exposes nine canonical files: `README.md`, `START_HERE.md`,
`AGENTS.md`, `preferences.md`, the three workflow guides, `runbooks/git-sync.md`,
and `templates/task.md`. Everything else is a read-only record (scoped by each
viewer's visible projects). Unknown files default to read-only; the policy is in
[`document_roles.go`](internal/workspace/document_roles.go).
Existing workspaces can add a root-level guide with
`-extra-guidance TEAM_RULES.md` (repeatable). Nested record paths are not allowed;
all normal tracked-file, symlink, revision, and backup checks still apply.

Only existing Git-tracked Markdown files can be opened in the guidance editor.
Explicit saves check workspace/queue locks and the file's SHA256 revision, write
a private backup, and replace the file atomically. A conflicting save preserves
your draft. Backups live in `~/.local/state/projengine/backups/` and do not
expire automatically. Guidance saves remain local edits for normal Git review
and sync.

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
| `-auto-publish-key` | disabled | Sign, verify and push each web task save using a dedicated SSH key, also sign explicit retries |
| `-disable-publish` | false | Require external Git publication while retaining local task edits and pending counts |
| `-published-branch` | `main` | Branch in the published repository |
| `-workspace-name` | `Workspace` | Label shown in the website |
| `-listen` | `127.0.0.1:8092` | Explicit loopback or private address |
| `-hosts` | `localhost,127.0.0.1` | Allowed HTTP hostnames; listen IP is also allowed |
| `-public-origin` | disabled | Explicit HTTPS origin for a private TLS proxy; secure cookies & redirects |
| `-api-tokens` | off | Enable project-scoped personal tokens and the agent endpoint |
| `-auth-db` | `~/.local/state/projengine/auth.db` | Private SQLite database for users, teams, and sessions (outside workspace) |
| `-admin-user` | `admin` | Bootstrap admin username when `-admin-password-file` is supplied |
| `-admin-password-file` | disabled | Private bootstrap admin password file (mode 600) |
| `-session-secret-file` | disabled | Separate private session-signing secret (mode 600) |
| `-backup-dir` | `~/.local/state/projengine/backups` | Backups outside the workspace |
| `-workspace-lock` | `~/.local/state/projengine/workspace.lock` | Shared writer lock |
| `-queue-lock` | `<workspace>/.projengine.lock` | Existing queue-helper lock path |
| `-extra-guidance` | none | Additional root-level guidance filename; repeatable |
| `-sync-status-file` | disabled | Health file from the optional sync service |
| `-version` | — | Print the version and exit |

Use a distinct state directory and lock when running multiple workspaces.
When adopting an existing workspace, point `-queue-lock` and the sync service's
`--queue-lock` at its current queue lock so existing writers keep coordinating.

All workspace views, APIs, WebSockets, and administration routes require
sign-in. Only `/login/`, `/public/*`, and minimal `/healthz/` are accessible
before authentication. The base configuration is for localhost or a trusted
private network; it rejects public/wildcard listen addresses and unexpected
Host headers. For a trusted private TLS proxy, include its hostname in `-hosts`
and set `-public-origin https://projects.example.test`. Non-`/healthz/` reads on
other allowed hosts redirect to that HTTPS origin, WebSocket upgrades use
`wss://`, and session and CSRF cookies use `Secure`. Forwarded headers cannot
change the trusted origin. See [SECURITY.md](SECURITY.md) and the
[deployment guide](deploy/README.md).

## Development

```sh
make check                 # Go race tests, vet, and Python integration tests
make build                 # native executable
make linux                 # Linux amd64 executable without CGO
npm ci                     # Node 24.15+; browser tests only
make browser               # uses installed Google Chrome
```

The embedded pixel landscape, icons and display type require no additional
build step. To change the artwork, regenerate the coastal palettes with
`node scripts/art/landscape.cjs` or the lettering with
`python3 scripts/art/lettering.py` (requires fontTools). The status icons
are in `internal/web/assets/marks.svg`.

Set `PLAYWRIGHT_CHROME` to a Chrome/Chromium executable if needed. Tests use
temporary workspaces and Git repositories. They cover live task changes,
authentication, file confinement, conflicts, read-only records, push syncing,
preserved drafts, and recovery without a page reload.

See [CONTRIBUTING.md](CONTRIBUTING.md) for the project layout and contribution
workflow, and [CHANGELOG.md](CHANGELOG.md) for the initial feature set.

## HTTP interface

| Endpoint | Purpose |
| --- | --- |
| `/login/`, `/logout/` | Sign-in form (rate-limited) and session sign-out |
| `/` | Authenticated overview; `?view=board`, `projects`, `activity`, or `workflow` |
| `/api/view/` | Authenticated TalkDOM HTML fragment with current filters |
| `/api/snapshot/` | Authenticated, visibility-filtered task data, commits, and sync status |
| `/api/ws/` | Authenticated same-origin WebSocket for scoped TalkDOM change notices |
| `/api/tasks/` | `GET ?id=...` task details/raw sections; `POST` creates a task in inbox |
| `/api/tasks/edit/` | `POST` structured task edits (and optional state change) with lock/revision checks |
| `/api/tasks/move/` | `POST` column move (drag-and-drop or keyboard/mobile control) |
| `/api/publish/` | `POST` explicit publication of local `tasks/` changes in `-published-repo` mode |
| `/healthz/` | Minimal 200/503 source health status |
| `/admin/` | Guidance editor, read-only records (`?section=records`), and Teams & users (`?section=team`) |
| `/admin/raw/` | Authenticated, visibility-scoped Markdown source |

The snapshot API contains task Markdown. Health checks report source
availability. `source` is `workspace` or `published`; `publishedCommit` identifies
the immutable commit behind a published view. `syncState` describes updates to
the displayed task source. In published mode, `checkoutSyncState` separately
reports the guarded working-copy sync, which can be busy while the board is current.

## License

[MIT](LICENSE). PubEngine and TalkDOM are also MIT licensed; dependencies retain
their own licenses. ProjEngine ships a generic starter workspace containing only
fictional examples.
