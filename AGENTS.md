# Agent guide

A local, read-only dashboard of INDA grading status per student and task. It is one Go binary (standard library only) with one embedded HTML page. Users are TAs, each running their own copy on macOS, Linux or Windows.

`README.md` is the user guide. `SPEC.md` defines the behaviour and is the source of truth; code comments cite its sections.

## Hard rules

- **Never write to GitHub.** Only `GET` requests, all through `Client.get` and `getOnlyTransport` in `internal/github`. The repobee token can probably write, so don't bypass or weaken this path. GraphQL is out because it needs `POST`.
- **Never expose the token.** Don't print, log, cache or send it to the browser. Don't open or print the repobee config; check only that it exists, and let the program report missing keys.
- **Never commit student data.** No real KTH ids, grades or student lists in code, tests, docs or commits. Tests use made-up names such as `alice` (student) and `carol` (teacher). Screenshots, such as `docs/screenshot.png`, must show made-up data and say so.
- **Stay local.** Bind to `127.0.0.1` only, and keep the `Host` and `Origin` checks in `Server.Handler`.
- **Contact GitHub only on a user-started sync**, never on page load, at startup or on a timer.
- **Syncs are all-or-nothing.** If any request fails, the old cache stays.
- **No third-party Go modules.**

## Set it up for a user

1. Check the prerequisites: `go version` at least the version in `go.mod`, and that the repobee config exists (section 7 of `SPEC.md` has its path on each system). If it doesn't, the user must set up repobee; don't ask them to paste a token into the chat.
2. Ask the user for the absolute path of their student list (one KTH id per line, the same as the student's GitHub login, blank lines ignored, no comments or extra columns). You don't need to read the list yourself.
3. Run `make settings`. It creates `~/.config/inda-dashboard/settings.json` and never overwrites an existing one. Without `make` (usual on Windows), check that the file doesn't exist, then copy `settings.example.json` there. The path is the same on every system.
4. Fill in `students_file` there. The path must be absolute or start with `~/`. On Windows, use `/` rather than `\`, which JSON would need doubled.
5. Run `go test ./... && go build ./cmd/inda-dashboard`.
6. Start it with `./inda-dashboard --no-open`. It blocks, so run it in the background. Check it with `curl -s http://127.0.0.1:4748/_inda/identity`, which answers `{"name":"inda-dashboard"}`.
7. Ask the user to open http://127.0.0.1:4748 and press **Sync**. Settings problems show on the page at once. A missing repobee config or student list is only reported by the sync.
8. Only on macOS, and only if the user wants it always on: stop the copy from step 6, then run `make install-agent`. This installs to `~/.local/bin` and adds a launchd agent that starts at login.

Setup needs no source edits. Never put a user's login or paths in tracked files.

## Settings

`~/.config/inda-dashboard/settings.json`, loaded and checked by `LoadSettings` in `internal/config`. It is re-read on every poll and sync, so edits need no restart. Unknown keys are errors.

| Key | Use |
|---|---|
| `students_file` | Required. `--students <path>` replaces it for a single run |
| `workbench_url` | Optional. Shows an **Assessment workbench** link to a separate local program that isn't in this repo. Leave it out unless the user has that program |

## Commands

| Command | Does |
|---|---|
| `make build` | Builds `./inda-dashboard` |
| `make settings` | Creates the settings file if there is none |
| `make test` | Runs all tests; needs neither GitHub nor a repobee config |
| `go vet ./...` | Static checks |
| `go test -run '^$' -bench . ./...` | Benchmarks for repo listing and state polls |
| `make install` | Builds, copies to `~/.local/bin`, restarts the launchd agent if it is installed |
| `make install-agent` / `make uninstall-agent` | Adds or removes the launchd agent (macOS only) |

The `make` commands are shortcuts. Everything needed to build, test and run also works with plain `go` commands.

Flags: `--port <n>` (default 4748), `--no-open`, `--wait` (wait for a taken port; used by launchd), `--students <path>`.

If a dashboard already holds the port, a second one opens that one in the browser (unless `--no-open`) and exits. To try a new build beside it, use another port. Both copies share the same cache file.

## Code map

Standard Go layout: the command is in `cmd/`, everything else in packages under `internal/`.

| Path | Contents |
|---|---|
| `cmd/inda-dashboard/main.go` | Flags, wiring, startup and shutdown |
| `cmd/inda-dashboard/browser.go` | Opening the browser on each system |
| `internal/config/settings.go` | The TA's own settings file |
| `internal/config/repobee.go` | Repobee config, its path on each system, and student list |
| `internal/grading/` | Grading rules: titles, cell status, answered and overdue |
| `internal/github/` | Read-only GitHub client: paging, error messages, grading issues, last komp comment |
| `internal/snapshot/sync.go` | `RunSync`: finds tasks, picks repos by scope, fetches at most 8 at a time |
| `internal/snapshot/cache.go` | `Snapshot`, and loading and saving the cache |
| `internal/server/server.go` | Sync state, JSON for the page, HTTP handlers |
| `internal/server/listen.go` | Taking the port and recognising a running dashboard |
| `internal/server/page.html` | The whole UI, embedded at build time, so rebuild after editing it |
| `launchd/`, `Makefile` | Autostart and install |
| `.github/workflows/test.yml` | Tests, builds and starts it on macOS, Linux and Windows on every push |

Tests and benchmarks sit next to the code they cover and use a fake GitHub server.

Imports go one way: `grading` ← `github` ← `snapshot` ← `server` ← `cmd`. `config` imports none of the others. Keep new rules in `grading`, not in `server`.

**Sync:** `POST /api/sync` → `Server.startSync` → `RunSync` → `Client` → `SaveCache`. Cells reach the page as they arrive, through the `Progress` interface.

**Answered komps:** repos are named `<kth-id>-task-<n>` and only that student has access besides the teachers. `KompFlags` therefore compares the last comment's author with the cell's student: a match means answered, and anyone else is a teacher. There is no list of teachers to configure.

**Display:** the page polls `GET /api/state`. Status, answered and overdue are worked out on each request and never cached, so changing those rules needs no new sync. Titles are filtered during a sync, so changing which titles count does need one.

## HTTP endpoints

| Endpoint | Answer |
|---|---|
| `GET /` | The page |
| `GET /api/state` | The grid and sync progress as JSON, with an `ETag`; `304` if unchanged |
| `POST /api/sync` | Starts a sync of graded tasks; `?scope=ungraded` or `?scope=all` for the others. `202` if started, `409` if one is running |
| `GET /_inda/identity` | Identifies the program |

`POST /api/sync` is the local server's own endpoint; the sync itself only sends `GET` to GitHub.

## Making changes

- Update `SPEC.md` when behaviour changes, and `README.md` when setup or use changes.
- Add or update tests for grading rules, sync scope and anything in the hard rules.
- If you change the cached structs incompatibly, raise `CacheVersion` in `internal/snapshot/cache.go`. Old caches are then ignored and the user has to sync again.
- Keep it working on all three systems. Choose by `runtime.GOOS` in a function that takes it as an argument, so every system's choice is tested everywhere, and use `filepath` for paths.
- Run `go vet ./... && go test ./...` before you finish.

## Known limits

- Starting at login is macOS only.
- On Windows, Python from the Microsoft Store may keep the repobee config in a private folder that the dashboard doesn't look in.
