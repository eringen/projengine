# Security boundaries

ProjEngine's base configuration is intended for localhost or a trusted private
network. The dashboard and snapshot API are not authenticated; permitted
clients can read task content. Only Markdown administration requires a login.
Use an SSH tunnel for remote access when appropriate.

Public/wildcard listen addresses and unexpected Host headers are rejected.
Forwarded client and scheme headers are not trusted. A private TLS proxy may
use `-public-origin https://projects.example.test` with its hostname explicitly
allowed. Admin origin checks then use that configured HTTPS origin, session and
CSRF cookies are Secure, and admin reads on other allowed hosts redirect there.
Direct HTTP dashboard reads remain available. The proxy must enforce the
intended private access boundary: its private upstream connection does not prove
that the original client is private. This option does not add dashboard
authentication or make public hosting safe by itself.

## Files and edits

- Task reads are confined with Go `os.Root`, reject unsafe directory shapes,
  skip symlink records, and limit files to 1 MiB and scans to 5000 tasks/32 MiB.
- Admin access is disabled until distinct private password and session-secret
  files are supplied. Use mode 600; do not commit them.
- Admin requests use session authentication, exact same-origin checks, and CSRF
  protection. Sessions expire; rotate the session secret to invalidate them.
- Nine canonical human guidance paths are editable by default. An operator can
  add specific root-level files with `-extra-guidance`; nested records remain
  excluded. Other Markdown is read-only in the UI and save handler. Files must
  already be Git-tracked.
- Saves use writer locks, SHA256 revision checks, private backups, and atomic
  file replacement. The editor cannot create, rename, delete, commit, or push.
- Markdown rendering and templates escape unsafe content. Responses are
  non-cacheable, framing is denied, scripts load from the same origin, and
  Markdown cannot fetch external images.

Keep backups and state outside the workspace; they can contain previous private
content. The optional sync service has separate permissions and only performs
clean fast-forwards of an explicitly configured local origin/branch. Its Git
hook is a notification mechanism, not an agent execution endpoint.

## Reporting

If GitHub private vulnerability reporting is enabled, use the repository's
Security tab. Otherwise, ask a maintainer for a private reporting channel
without posting exploit details or sensitive data in a public issue. Include
the affected version, a minimal synthetic reproduction, and the observed impact.
