# Execute work

Sync the workspace, read the task, and claim ownership:

```sh
python3 tools/tasks.py move TASK-ID active --owner YOUR-NAME
```

Check for overlapping work on the same system. Make focused changes in the
product repository. Keep Handoff current at meaningful checkpoints with facts,
remaining work, and the next action. Preserve others' edits. If blocked, record
the blocker and the smallest action needed to proceed.

When automatic Git syncing is enabled, shared operations use the configured
workspace lock; the task helper separately locks local queue edits. Do not
reset a checkout or overwrite another contributor's draft to resolve a delay.
