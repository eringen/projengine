# Deployment and Git push updates

The app runs on Linux or macOS. The optional persistent service and Git wake-up
integration use Linux systemd user units. No public webhook endpoint is needed.

## Run the app

Build with `make build` on the target OS, or `make linux` for Linux amd64. Copy
the executable to the target host and point `-workspace` at its Markdown
checkout. Keep the application and workspace in separate repositories.

The default listener is `127.0.0.1:8092`. An SSH tunnel provides remote access
without opening a public HTTP endpoint:

```sh
ssh -L 8092:127.0.0.1:8092 user@server.example.test
```

For a trusted private network, explicitly set its private IP and allowed DNS
name with `-listen` and `-hosts`. Configure the host firewall for the intended
clients. The app does not trust forwarded client or scheme headers.

For a Linux user service, adapt [projengine.service](projengine.service). Its
example paths are `~/.local/bin/projengine` and `~/projects/workspace`. It includes
admin flags, so run `python3 scripts/init-admin.py` first. Remove
`-sync-status-file` if you are not enabling automatic Git sync. Copy the reviewed
unit to `~/.config/systemd/user/`, then enable it:

```sh
systemctl --user daemon-reload
systemctl --user enable --now projengine.service
```

The unit keeps Git metadata, agent records, and by default `tasks/` read-only
in the web process. Private auth/team storage (`~/.local/state/projengine/auth.db`
and its SQLite WAL files), backups, writer locks, and human guidance files remain
writable. To enable browser task creation, edits, and card moves, remove
`-%h/projects/workspace/tasks` from `ReadOnlyPaths`. When `tasks/` is mounted
read-only, ProjEngine automatically detects it and disables task write UI and
APIs. Long-term operation after logout requires user lingering, subject to the
host's policy.

## Enable push-driven workspace syncing

This integration is for a bare Git repository and its checkout on the **same
host**, owned by the service account. The checkout's `origin` must be the
absolute path to that bare repository. All Git activity is local.

For example, after creating a workspace repository:

```sh
git clone --bare /path/to/workspace "$HOME/git/workspace.git"
git clone "$HOME/git/workspace.git" "$HOME/projects/workspace"
python3 deploy/configure-sync.py \
  --checkout "$HOME/projects/workspace" \
  --origin "$HOME/git/workspace.git" \
  --branch main
```

Use directories that do not already exist when cloning. The configurator:

1. Checks that the checkout and local origin match.
2. Preserves any unrelated existing `post-receive` hook and refuses to replace it.
3. Installs the notification hook and writes its path/branch to the bare repo's
   local `projengine.notifyFile` and `projengine.branch` Git settings.
4. Generates units using the current Python interpreter, Git executable path,
   supplied repository paths, and branch.

It does **not** start services. Review the generated units in
`~/.config/systemd/user/`, then run:

```sh
systemctl --user daemon-reload
systemctl --user enable --now projengine-sync.path projengine-sync.timer
```

Start the web app with these additional flags (use your actual branch):

```sh
-published-repo "$HOME/git/workspace.git" -published-branch main \
-sync-status-file "$HOME/.local/state/projengine/sync-status.json"
```

Add them to the web service's `ExecStart`, and add the bare repository to its
`ReadOnlyPaths` (for the example: `%h/git/workspace.git`). The web service needs
read access to that repository, never write access. It polls the branch once per
second and reads task blobs and activity from a pinned commit. It needs neither
the checkout locks nor the notification hook to show a push; the hook continues
waking the separate checkout synchronizer. Restart the web service after
changing its unit. The service example includes only the sync-status flag by
default, so local-only installations do not require a bare repository. `--state-dir`, `--lock`, and
`--unit-dir` override configurator paths. Keep the application's workspace lock
and sync service's `--lock` identical. The supplied unit names describe one
workspace per service account; adapt names and state paths for multiple ones.
For an existing task helper, set `--queue-lock` to its existing regular lock file
and pass the same path as `-queue-lock` to the web app. Otherwise both default
to `.projengine.lock` in the checkout. Keep it distinct from the workspace lock.

The notification uses `PathExists`, and the service consumes it before reading
Git. A push arriving during a sync leaves a fresh notification for the next run.
An independent five-second timer retries when a writer was busy and maintains a
health timestamp. No agent is started by a push.

## What happens when syncing is blocked

The sync service takes the shared workspace lock, then `.projengine.lock` in
the checkout. It only fast-forwards a clean configured branch. It never resets,
cleans, stashes, creates commits, pushes, or executes Git hooks.

- Active writer: retry after the writer releases its lock.
- Local draft: review, commit/push or otherwise resolve it without discarding work.
- Unexpected branch: finish that work and deliberately return to the configured branch.
- Diverged history: reconcile it through the normal review process.

With `-published-repo`, the board stays current throughout these conditions.
The editor, local task writes, and Agent records collection remain on the
working copy and can lag behind; writer locks still prevent saves during active
work. Uncommitted local task changes show a project-scoped pending-publication
banner until explicitly published (using the board's **Publish changes** action
when Git write access to the local checkout and bare repo is granted, or via
normal manual `git commit && git push`). Administrators can publish any pending
`tasks/` changes; non-admins can publish only when their project grants cover
every pending task change in the checkout (instruction editing alone does not
authorize task publication). For signed commits or read-only Git mounts,
pass `-disable-publish` to hide the button and reject browser publication.
Authorized users can still save drafts when `tasks/` is writable. Review, sign,
and push those changes through your Git workflow. When enabled, browser
publication creates unsigned commits limited to `tasks/`. A rejected push
leaves the local branch, staging area and drafts intact. The snapshot API exposes the published commit
and separate `checkoutSyncState`.

Without that flag, the board follows local files and displays why incoming
updates are waiting. A stale or missing status file produces a warning in this
local mode. Check checkout sync status without exposing credentials:

```sh
cat ~/.local/state/projengine/sync-status.json
systemctl --user status projengine-sync.path projengine-sync.timer
journalctl --user -u projengine-sync.service -n 20 --no-pager
```

The task helper locks queue writes. Long-running workspace writers should also
hold the configured workspace lock; on Linux, `flock` can wrap the operation.
Do not run a sync command while holding that same lock yourself.

## Update and recover

Build and test the replacement, preserve the current binary, install the new
one by atomic rename, and restart only `projengine.service`. Re-run the sync
configurator and reload units if their configuration changed. Keep state and
credentials outside the source checkout.

Admin backups are private JSON files containing path, previous revision, and
content. Review a backup before restoring it, acquire both writer locks, and
restore only the selected file. There is no automatic expiration or restore UI.

To stop automatic sync, disable its `.path` and `.timer` units, then stop
`projengine-sync.service`. Remove the notification hook only after checking it
still matches [post-receive](post-receive); preserve other hook integrations.
Restore the prior app binary/unit to roll back the website. Workspace content
and credentials are not part of an application rollback.

## Private HTTPS reverse proxy

When TLS terminates at a trusted private proxy, configure both its hostname and
its exact browser-facing HTTPS origin:

```sh
./bin/projengine -listen 127.0.0.1:8092 \
  -hosts localhost,projects.example.test \
  -public-origin https://projects.example.test
```

Add the usual workspace/admin flags for an existing installation. The origin
accepts only HTTPS with an allowed hostname, optional port, and no path, query,
credentials, or fragment. The proxy must preserve Host and forward requests to
the private listener. No forwarded scheme or client header is trusted.

All non-`/healthz/` reads on other allowed hosts redirect to the configured
HTTPS origin, and all writes and WebSocket upgrades (`wss://`) must originate
from that exact HTTPS origin. Session and CSRF cookies use `Secure` and
`HttpOnly`. Verify sign-in, live WebSocket updates, task/guidance saves, and
sign-out through the proxy, not just the home page. Ensure the reverse proxy
forwards `Upgrade` / `Connection` headers for `/api/ws/` and remains restricted
to the intended private network.
