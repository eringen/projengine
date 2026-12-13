# Verify and close

Read the completion checks and inspect the actual behavior. Use appropriate
unit tests, integration checks, browser checks, or a human observation. A command
succeeding or a service being healthy is only evidence for what it checked.

Write Result and Evidence with the outcome, relevant commands, and known limits.
Then close the task:

```sh
python3 tools/tasks.py move TASK-ID done --owner YOUR-NAME
python3 tools/tasks.py check
```

Review the diff and sync according to the team's Git process. To reopen completed
work, move it to inbox, update its scope, and proceed through ready and active.
