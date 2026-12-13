# Git workflow

Keep the workspace in its own repository. Pull before starting shared work,
review local changes, and push reviewed commits so other clones can follow.
Use your own configured Git identity and the team's signing policy.

```sh
git status --short
git pull --ff-only
python3 tools/tasks.py check
git diff --check
git diff
# Stage only reviewed files, commit, then push.
```

An optional ProjEngine sync service follows pushes from a local bare Git server.
It only fast-forwards a clean checkout on the configured branch while holding
workspace and queue locks. Drafts, unexpected branches, and diverged histories
are preserved. The board explains when incoming updates are waiting.

Resolve a dirty or divergent checkout through review. Do not force-push, reset,
or discard another contributor's changes to make the dashboard appear current.
Saving guidance in the web editor leaves a local edit for normal Git review.
