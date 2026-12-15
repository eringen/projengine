# Following projects and assignees

Open a task and choose **Follow** under Project or Assignee. You can also click
a name on a card to browse that work and follow it from the heading. **Following**
in the sidebar includes tasks from any project or assignee you follow. A task
that matches both appears once. Select a project and an assignee together to
see their intersection. **Unread** uses the last revision you opened. Browsing
the feed leaves your unread tasks intact.

Use **Manage follows** to find people and projects, unfollow or follow again.
Preferences belong to your signed-in account and workspace path. They sync
between sessions using the private auth database and stay outside Git. Each
viewer sees subjects with visible tasks. A preference can become dormant when
a subject has no visible tasks and resume when visible work returns.

## Start without configuration

A personal workspace can follow the exact system or owner on any task.
A team can use local account display names and **Assign to me** in the editor
when authorized. Duplicate display names include the underlying ID. The
existing workflow still decides who can claim, transfer or release work.
An owner can be a person, a local identifier or an automation session.

For a new task, start from a project to preselect it. Enter a name or ID to
find an existing match. Use tags for features, topics or events. Confirm
**Create a separate project** only for independent work. A new project needs
a lowercase ID made of letters, digits and single hyphens between words.

## Optional shared directory

An event team might manage venue access and ticket sales separately while
everyone follows the same festival. Create `projengine.json` in the workspace
root. All sections except `version` are optional. A human-only team can omit
both `assignees` and `repositories`.

```json
{
  "version": 1,
  "projects": [
    {
      "id": "festival",
      "name": "Reading Festival",
      "systems": ["venue", "tickets"],
      "default": "venue",
      "aliases": ["Book Fair"]
    }
  ],
  "assignees": [
    {
      "id": "press",
      "name": "Press desk",
      "owners": ["news-desk"],
      "prefixes": ["press-run-"]
    }
  ],
  "repositories": {"ticket-shop": "tickets"}
}
```

- Keep IDs stable when changing display labels. Each system belongs to at most
  one group. If multiple members are writable and there is no default, select
  the intended system explicitly. An exact system ID takes precedence.
  Name lookup ignores case, spaces, hyphens and underscores. Ambiguous matches
  require a choice. Restricted viewers can use visible names and IDs.
- Use display names safe for every reader of any member system. Project
  aliases and repository hints are workspace configuration. Never put
  credentials, host paths or confidential names in the file.
- Exact local accounts take priority over owner mappings. Exact owner mappings
  take priority over literal prefixes. Overlapping prefixes for different
  assignees keep the exact owner. A display group cannot claim tasks, receive
  manual waits or authorize access. The task file keeps its exact owner.
- The board reads the file from the same source as tasks, including the
  pinned commit in published mode. A missing file needs no migration. Invalid
  files produce a warning and fall back to exact IDs. The file must be a
  regular UTF-8 JSON file up to 128 KiB.
- Grouped filters use `?view=board&collection=festival&assignee=press`.
  Old `project` and `owner` links keep their exact semantics. A group and
  its individual IDs have independent follows. Follow the new group after
  combining previously separate projects.

## Preview and roll out a grouping

Administrators can open **Projects → Organize projects** to select ungrouped
systems. Choose **Group**, **Keep separate** or **Skip**. The first selected
system in display order supplies the initial group ID. Review the affected
task counts and download a draft. Each preview starts from the current shared
directory. Nothing is published from this form.

Check the proposed file against the latest workspace and adjust defaults,
aliases or assignee rules before saving. These commands run in a workspace
with the current starter helper.

```sh
python3 tools/tasks.py projects --preview path/to/proposed.json
python3 tools/tasks.py projects
python3 tools/tasks.py projects "Book Fair"
python3 tools/tasks.py projects --repo ticket-shop
python3 tools/tasks.py new flyers --area docs --title "Print flyers" --system "Book Fair"
python3 tools/tasks.py check
```

Name and repository lookups and capture use the installed example directory.
Review the diff and publish the file using your ordinary Git workflow.
Revert the directory change to undo a grouping. No task move or rewrite is
required. Web grants, dependencies, publication checks and active slots
continue to use the exact systems, even inside a group.

The helper lists unmapped systems for review and suggests similar spellings.
With a directory, an unknown ID for a new task needs `--new-project`.
Without one, existing scripts using explicit IDs keep working. Direct Git
imports remain readable. Older workspaces can adopt the lookup commands by
reviewing the changes to `examples/workspace/tools/tasks.py` against their
local helper. The web app does not depend on a Python installation.
