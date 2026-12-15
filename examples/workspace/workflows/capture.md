# Capture work

Start with a concrete request. Search existing tasks before creating another.
Run `python3 tools/tasks.py projects` to review existing work areas before
choosing a new name. Use `python3 tools/tasks.py projects "Project name"` to
resolve an ID, or `python3 tools/tasks.py projects --repo NAME` for a configured
repository. Keep related work in the same project and use tags for topics.
When a name is ambiguous, choose the exact system that will be changed.
Use `--new-project` only for genuinely independent work. Display groups never
change the exact owner or system used for claims and permissions.

Use `python3 tools/tasks.py new ID --title TITLE --area AREA --system SYSTEM` to
create an inbox item. Choose a short, lowercase, hyphenated ID.

Fill Outcome, Context, and Scope. Once the approach and completion checks are
clear, move it to ready. Keep uncertain requests in inbox with the next missing
information in Handoff. Capturing a task does not authorize deployment or start
an agent automatically.
