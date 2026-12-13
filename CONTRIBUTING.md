# Contributing

Keep changes focused and explain the behavior they improve. Open an issue for a
large design change before investing in an implementation. Never include real
workspace data, credentials, private hosts, or service configuration in fixtures.

## Project layout

- `cmd/projengine`: flags, startup, and shutdown.
- `internal/workspace`: task parsing, snapshots, guarded guidance saves, sync health.
- `internal/web`: PubEngine integration, templates, TalkDOM behavior, and assets.
- `examples/workspace`: fictional tasks and reusable Markdown guidance.
- `scripts`: workspace and admin initialization.
- `deploy`: optional local Git notification and synchronization tools.
- `test`: browser and Python integration tests using temporary repositories.

Run `make check` and `make build`. For web changes, also run `npm ci` and
`make browser` with Node 24.15+ and Google Chrome. Set `PLAYWRIGHT_CHROME` for a
different Chromium executable. `make linux` checks the Linux amd64 build.

Keep templates accessible, preserve focused inputs during live updates, and
test failure behavior as well as success. Tests must never touch a real project
workspace or publish anything. Update documentation when flags, task formats,
or security boundaries change.

Contributions are under the repository's [MIT license](LICENSE). Dependency
changes must preserve their original license requirements.
