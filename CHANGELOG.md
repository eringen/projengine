# Changelog

## Unreleased

- Separate claimable work from all Ready tasks and explain occupied project slots.
- Add same-project dependencies, optional task metadata, explicit manual waits,
  owner handoffs and live Attention queues.
- Validate claims before writing and check the candidate Git tree before publication.
- Add original pixel landscapes, display lettering and status icons across four themes.

## 0.2.0

- Require sign-in across all workspace views, JSON snapshots, task APIs,
  WebSockets, and admin routes (keeping `/login/`, `/public/*`, and minimal
  `/healthz/` public). Redirect all non-`/healthz/` reads to `-public-origin`
  with `Secure`/`HttpOnly` cookies when configured.
- Add persistent private SQLite auth and team storage (`-auth-db`, mode `0600`)
  with Argon2id password hashing, login rate limiting, last-admin protection,
  multi-team project visibility/edit/move grants, and immediately grantable or
  revocable per-user instruction editing.
- Add automatic unique lowercase `tsk-...` task IDs in the web app and starter
  CLI, structured task creation and lossless surgical Markdown editing,
  drag-and-drop plus keyboard/mobile card moves, full workflow/claim parity
  with `tools/tasks.py`, dual locks, expected state + SHA-256 revision conflict
  protection, and explicit publication (`Publish changes`) for `-published-repo`
  mode.
- Switch live board updates to authenticated same-origin TalkDOM WebSockets
  with keyed morphs, scoped per-project change notices, zero idle browser
  polling, fallback polling during outages, stale-response rejection, and
  draft-preserving session expiry handling (`4401`).

## 0.1.3

- Follow published tasks directly from a local bare Git repository, even while
  long-running jobs hold working-copy locks. Pin task content and activity to
  one commit; cache unchanged commits and preserve the last view during outages.
- Label published views and distinguish working-copy documents and sync status.
  Existing editor locks, read-only records, and guarded pulls remain in place.
- Cover locked-checkout pushes in browser and reader tests; wait for healthy
  proxy fixtures before testing authentication.

## 0.1.2

- Support an explicit HTTPS origin behind a private reverse proxy, including
  canonical admin redirects, secure cookies, and unchanged origin/host guards.

- Add four selectable colour themes (`Default`, `Nord`, `Solarized Light`, and
  `Adwaita`) adapted from Nanolytica, with per-browser `localStorage`
  persistence (`projengine-theme`) and synchronous pre-paint restoration.

## 0.1.1

- Reuse an existing workspace's queue lock in the editor and sync service.
- Configure extra root-level human guidance without changing application code.

## 0.1.0

- Live Markdown task board, project views, activity, and workflow diagram.
- Generic workspace name, agent-neutral guidance, and fictional demo tasks.
- Guidance editor with authentication, previews, backups, and revision checks.
- Separate read-only agent records.
- Optional local Git push notifications, safe fast-forward syncing, and visible delays.
- Workspace/admin setup tools, portable Linux sync configuration, and MIT license.
