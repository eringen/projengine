# Project workspace

This folder is a portable workspace for people and coding agents. Tasks, guidance,
and handoffs are ordinary Markdown files. ProjEngine turns them into a live board.
The bundled tasks and notes are fictional examples, not real project history.

Start with [START_HERE.md](START_HERE.md). Edit [preferences.md](preferences.md)
and [AGENTS.md](AGENTS.md) to reflect your team. The app's Instructions view keeps
these human inputs separate from read-only task records and notes.

## Layout

- `tasks/inbox`, `ready`, `active`, `done`: task state comes from its folder.
- `workflows/`: capture, execute, and verify guidance.
- `templates/task.md`: the common task format.
- `runbooks/`: operational guidance, including the Git workflow.
- `history/`, `handoffs/`, `systems/`: optional reference records.
- `tools/tasks.py`: local task helper; Python 3, no external packages.

## Work with tasks

```sh
python3 tools/tasks.py status
python3 tools/tasks.py new improve-search --title "Improve search" --area product --system docs-portal
# Fill Outcome, Approach, and Completion checks in the new Markdown file.
python3 tools/tasks.py move improve-search ready
python3 tools/tasks.py move improve-search active --owner alex
# Record the result and evidence before closing.
python3 tools/tasks.py move improve-search done --owner alex
python3 tools/tasks.py check
```

The helper coordinates local queue writes. It does not run an agent, commit,
push, deploy, or prove the truth of completion evidence. Review changes and
sync them through your normal Git process.
