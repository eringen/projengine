# Changelog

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
