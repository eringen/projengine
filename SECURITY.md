# Security boundaries

ProjEngine is designed for localhost or a trusted private network and requires
sign-in for all workspace views, JSON snapshots, task APIs, live WebSocket
updates, and administration routes. Only `/login/`, `/public/*`, and minimal
`/healthz/` are accessible without an authenticated session. Use an SSH tunnel
or private reverse proxy for remote access when appropriate.

Public/wildcard listen addresses and unexpected Host headers are rejected.
Forwarded client and scheme headers are not trusted. A private TLS proxy may
use `-public-origin https://projects.example.test` with its hostname explicitly
allowed. All origin checks (forms, JSON writes, and WebSocket upgrades) then
enforce that exact HTTPS origin, session and CSRF cookies set `Secure` and
`HttpOnly`, and non-`/healthz/` reads on other allowed hosts redirect there.
Keep the proxy restricted to the intended private network.

## Accounts, teams, and live connections

- Users, Argon2id password hashes, sessions, teams, and project grants live in
  a private mode-`0600` SQLite database (`-auth-db`) that must stay outside the
  Git workspace checkout.
- Sign-in is protected by IP and account failure rate limiting, constant-time
  password verification, CSRF tokens, and exact `Origin` checks.
- Project visibility and editing are enforced server-side from the union of a
  user's team grants. Restricted users cannot inspect hidden projects via direct
  links, filters, counts, snapshots, activity commits, agent records, raw
  endpoints, or WebSocket notices.
- `GET /api/ws/` validates session authentication and exact `Origin` before
  upgrading, enforces per-user and global socket caps (`429`), sends periodic
  heartbeats, disables TalkDOM raw server commands (`allowServerTriggers = false`),
  and revalidates permissions on every event and permission change. Logout,
  disable, or password reset immediately closes active sockets with code `4401`.
- Last-admin protection prevents removing, demoting, or disabling the final
  active administrator.

## Files, task writes, and publication

- Task reads are confined with Go `os.Root`, reject unsafe directory shapes,
  skip symlink records, and limit files to 1 MiB and scans to 5000 tasks/32 MiB.
- Published views read regular Git blobs from a pinned commit in an explicitly
  configured local bare repository. Tree output, file count, blob sizes, total
  content, and command duration are bounded; symlinks and Git replacement
  objects cannot substitute content.
- Task creation, structured edits, and card moves hold both the workspace and
  queue locks, reload the task by ID from disk, authorize against stored and
  target projects plus active-claim ownership (never trusting submitted `system`
  or `owner` fields), verify both expected column and SHA-256 revision, write
  private backups outside the repo, and leave a single task file after moves.
  Task deletion is intentionally unsupported.
- Explicit browser publication (`POST /api/publish/`) checks live permissions
  under both writer locks against the entire pending `tasks/` change set before
  staging anything: admins may publish any `tasks/` changes, while non-admins
  require project grants covering every pending task (including both sides of a
  project transfer). Instruction editing stays independent and never authorizes
  task publication. Pending counts, file paths, and WebSocket publish notices
  are filtered to each viewer's visible projects. Publication commits only
  `tasks/`, preserves unrelated local drafts, and rolls back its unpushed commit
  if the bare repository rejected the push.
- With `-auto-publish-key`, every web task commit uses a dedicated SSH key
  held by the service. The server verifies the signature against its companion
  public key before pushing. Automatic publication checks the session again
  and stages only the saved task, including both paths for moves. Signing or
  verification errors leave a draft. Manual retries also require signatures.
  Protect the key and its public file from changes by the service. A service
  signature identifies the publisher. The author's identity comes from the
  application session.
- Nine canonical human guidance paths are editable by admins and users granted
  `can_edit_instructions`. An operator can add specific root-level files with
  `-extra-guidance`; nested records remain read-only.
- Markdown rendering and templates escape unsafe content. Responses are
  non-cacheable, framing is denied, scripts load only from `'self'`, and
  Markdown cannot fetch external images.

Keep auth storage, backups, and state outside the workspace; they contain
credentials or previous private content. The optional sync service has separate
permissions and only performs clean fast-forwards of an explicitly configured
local origin/branch. Its Git hook is a notification mechanism, not an agent
execution endpoint.

## Reporting

If GitHub private vulnerability reporting is enabled, use the repository's
Security tab. Otherwise, ask a maintainer for a private reporting channel
without posting exploit details or sensitive data in a public issue. Include
the affected version, a minimal synthetic reproduction, and the observed impact.
