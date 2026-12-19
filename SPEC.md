# INDA grading dashboard: MVP spec

A local, read-only dashboard showing the grading status of one TA's students across the weekly INDA tasks. Each TA runs their own copy; see [`README.md`](README.md) for setup.

## 1. Background

Students push each weekly task to a repo named `<kth-id>-task-<n>` in the `INDA-26` org on KTH GitHub Enterprise (`gits-15.sys.kth.se`). TAs grade by opening an issue titled `Pass`, `Komp` or `Fail` on that repo. Repobee can list these issues, but it takes about 30s per task and only shows one task at a time.

## 2. Hard rules

1. **Read-only.** The program never writes to GitHub. It only sends HTTP `GET` requests, and the GitHub client exposes no other method. This matters because the token in the repobee config can probably write. GraphQL is not used, since it needs `POST`.
2. **Local only.** The server binds to `127.0.0.1`. Grades stay on the TA's own computer.
3. **The token stays on the server.** It is never sent to the browser, logged or written to the cache.
4. **No fetching on page load.** Only the Sync button contacts GitHub.

## 3. Grid

- **X-axis:** tasks in numeric order, one column per task, labelled along the top.
- **Y-axis:** students from the roster, one row per KTH id, sorted alphabetically.
- Student and task headers stay visible when scrolling.
- The page itself must not scroll sideways on a normal desktop width; the grid scrolls inside its own container if it can't fit, which with many students can happen vertically on a small laptop screen.

### 3.1 Roster

Read from `students_file` (see section 7), one KTH id per line, ignoring blank lines. It is re-read on every sync. Other TAs' students are not shown.

### 3.2 Tasks

Discovered on every sync. A task gets a column if at least one roster student has a repo named `<kth-id>-task-<n>`, so new weeks appear automatically and tasks with no grades yet show as empty columns.

### 3.3 Cell status

A **cell** is one student's status for one task. A **grading issue** is an issue whose title matches this regex, after excluding pull requests:

```
(?i)^\s*(pass|fail|komp)\s*$
```

Everything else (student-created `Exercise 3.1 …` issues, `🎯 Getting Started` and so on) is ignored. Any author counts, because grades come from several TAs and not only from the one running the dashboard.

Only the number of **open** grading issues decides the status. Older closed issues are normal history (a `Komp` closed when `Pass` arrives) and don't affect a cell that has one open issue.

| Open grading issues | Closed grading issues | Status | Appearance |
|---|---|---|---|
| exactly 1, `pass` | any | Pass | green |
| exactly 1, `komp` | any | Komp | yellow |
| exactly 1, `fail` | any | Fail | red |
| 0 | 0 | None | empty |
| 0 | 1 or more | **Needs fixing** | neutral grey with `!` |
| 2 or more | any | **Needs fixing** | neutral grey with `!` |

A student with no repo for a task shows as an empty cell. Its hover text says the repo is missing.

### 3.4 Answered and overdue komp

Task repos are named `<kth-id>-task-<n>`, and the KTH id is the student's GitHub login. The only student with access to a repo is its own, so a comment by anyone else is a teacher's. No list of teachers is needed.

A cell with status Komp has **the student answered** when the last comment on its open `Komp` issue was written by the repo's own student (case-insensitive). This takes priority: such a cell is never overdue.

Otherwise the komp is waiting on the student, and it is **overdue** when 7 × 24 hours or more have passed since the later of the issue being created and the last comment.

- Answered cells stay yellow and get a blue border (`--answered`: strong blue in light mode, light blue in dark mode).
- Overdue cells stay yellow and get a clearly visible border (`--overdue`: dark rust in light mode, white in dark mode, because orange is hard to see on yellow).
- Overdue is worked out when the page renders, not at sync time, so a komp can become overdue without a new sync.
- The age is not printed in the cell; it appears on hover.
- Only Komp cells get either flag. Needs-fixing cells never do.

### 3.5 Hover and click

**Hover** shows a popup: student, task, status, then each grading issue with its title, state, author, created date and age, plus who wrote an open komp's last comment and when. Needs-fixing cells list every issue involved, open and closed, so the problem is obvious.

**Click** opens a new tab, and the dashboard itself changes nothing:

| Cell | Opens |
|---|---|
| Pass, Komp or Fail | the open grading issue |
| Needs fixing or None | the repo's issues page |
| Missing repo | nothing |

### 3.6 Legend and counts

The legend under the grid explains every state: Pass, Komp, Komp with the student answered, Komp overdue, Fail, None and Needs fixing. It shows a live count for answered komps, Komp overdue and Needs fixing, since those are the cells that need action.

## 4. Sync

- A **Sync** split button in the page header starts a sync. Both of its halves are disabled while one runs, and it shows progress (`Syncing 87/216 repos`).
- A task is **graded** when at least one student has a grading issue, open or closed, cached for it.
- The button and its dropdown decide which repos are fetched. Every other repo keeps its cached issues:

| Action | Fetches |
|---|---|
| **Sync** | graded tasks, except cells cached as Pass |
| **Sync ungraded tasks** (dropdown) | tasks that aren't graded, so run it once grading of a new task has started |
| **Sync all** (dropdown) | every repo |

- **Sync** doesn't see a change to a cell cached as Pass (a closed `Pass`, a second grading issue) or the first grade on an ungraded task. A repo that is new since the last sync shows as empty until a sync covers it.
- The repo list is always fetched, so new tasks, new repos and deleted repos are picked up. With no cache, or a cache from another org, every action fetches every repo.
- A second sync request while one is running gets `409`.

Steps:

1. Read the settings, the repobee config and the roster.
2. `GET /orgs/{org}/repos` (all pages, at most 8 at a time once the first page says how many there are) to find roster students' task repos and discover tasks.
3. `GET /repos/{org}/{repo}/issues?state=all&per_page=100` (all pages) for each repo being fetched, with at most 8 requests at a time. Skip anything with a `pull_request` field.
4. For each open `Komp` issue with comments, `GET /repos/{org}/{repo}/issues/{n}/comments?per_page=100` (all pages) and keep the newest comment's author and time.
5. Write the new cache and update the page.

**Results appear as they arrive.** Once the repo list is in, the grid shows the sync's tasks and repos, with each cell being fetched pulsing (or dimmed, under reduced motion) and showing its cached status until its response arrives. The legend gains a Fetching entry during that time. **Last synced** doesn't move until the sync completes, and updating the page must not disturb scrolling or an open popup.

**Polling.** The page asks its own server for the state every 150 ms during a sync and every 30 s otherwise, but only while its tab is visible; coming back to the tab refreshes at once. Each answer has an `ETag`, and an unchanged state is answered with an empty `304`.

**Syncs are all-or-nothing.** The cache and **Last synced** only change when every request has succeeded. If any request fails, the previous cache is kept unchanged, the grid goes back to it (or to the empty state, on a first sync), and the page shows the error next to the last-synced time. A partly fetched grid is only ever shown while the sync is visibly running. `403`/rate-limit responses and network errors (for example, not being on a network that can reach KTH) get a readable message.

## 5. Cache and freshness

- Stored at `~/.cache/inda-dashboard/cache.json`, outside the project folder so grades can't be committed by accident. File mode `0600` (on Windows, the user folder's own permissions apply), written to a temp file and then renamed so a crash can't corrupt it.
- Contains a schema version, `synced_at`, the roster, the tasks, and per cell whether the repo exists, plus its grading issues (`number`, `title`, `state`, `author`, `created_at`, `html_url`, and for an open komp `last_comment` with its `author` and `created_at`). Non-grading issues are not stored.
- On start the server loads the cache and displays it without contacting GitHub. With no cache, the page shows an empty state prompting the first sync. An unreadable cache or one with an unknown schema version is treated the same way.
- **Last synced** is always visible in the header, both relative and absolute: `Last synced 2 hours ago · 4 Nov 14:32`. The relative part updates while the page is open.

## 6. Tech and style

- **Go**, standard library only, with one embedded HTML page.
- **Systems:** macOS, Linux and Windows. Only starting at login is limited to macOS.
- Run with `inda-dashboard [--port <n>] [--no-open] [--wait] [--students <path>]`. Default port `4748`. Opens the browser unless `--no-open` is passed. If an INDA dashboard already runs on the port, it opens that one and exits. If another program holds the port, it exits with an error and doesn't switch ports. With `--wait`, it waits for the port to free up in both cases.
- **Always on (macOS):** `make install-agent` sets up a launchd agent (`local.inda.dashboard`) that starts the dashboard at login with `--no-open --wait` and restarts it if it dies. It only serves the cache until Sync is pressed, so rule 4 in section 2 still holds. `make install` restarts it on a new build, and `make uninstall-agent` removes it.
- **Style:** CSS variables for shared colours (`--bg`, `--fg`, `--muted`, `--line`, `--card`, `--warn`), system font, 14px base size, rounded squares, dark popup, and light and dark mode via `prefers-color-scheme`. Pass, Komp and Fail colours must stay easy to tell apart in both modes.

## 7. Configuration

GitHub access needs no new setup, because it is read from the existing repobee config. Repobee picks its folder with the `appdirs` library, and the dashboard looks in the same place:

| System | Repobee config |
|---|---|
| macOS | `~/Library/Application Support/repobee/config.ini` |
| Linux | `$XDG_CONFIG_HOME/repobee/config.ini`, or `~/.config/repobee/config.ini` if that isn't set |
| Windows | `%LOCALAPPDATA%\Simon Larsén\repobee\config.ini` (the extra folder is repobee's author) |

These keys are used:

| Key | Use |
|---|---|
| `base_url` | API base (`https://gits-15.sys.kth.se/api/v3`) |
| `org_name` | Org (`INDA-26`) |
| `token` | API auth |

Each TA's own settings are in `~/.config/inda-dashboard/settings.json`, outside the project folder so that updates never conflict with them. `make settings` creates it from `settings.example.json`.

| Key | Use |
|---|---|
| `students_file` | Required. The roster path, absolute or starting with `~/`. Repobee's own `students_file` can't be used because it is relative. `--students <path>` replaces it for one run |
| `workbench_url` | Optional `http` or `https` address. The page header shows an **Assessment workbench** link to it, and no link without it |

The settings are re-read on every poll and sync, so a change needs no restart. If the file is missing, incomplete or has an unknown key, the page says what to fix and still shows the cached grid, and a sync fails with the same message.

## 8. Out of scope for the MVP

- Any writing to GitHub: creating, closing or editing issues, or fixing needs-fixing cells from the dashboard.
- Automatic or scheduled syncing.
- Hosting, login, or one shared instance for several TAs.
- Filtering, sorting controls, statistics, or running tests.
- Other TAs' students.

## 9. Acceptance check

1. A code search confirms the GitHub client can only send `GET`, and a test fails if any other method is attempted.
2. The status logic has unit tests for every row in section 3.3, title matching (`PASS`, `komp `, `Komp - see notes`, `Exercise 3.1`), pull request exclusion, the exact 7-day overdue boundary, and the answered and overdue rules in section 3.4.
3. A full sync gives the same statuses as `repobee issues list` for the same students and tasks.
4. A failed sync (for example, a bad token) leaves the grid and last-synced time unchanged and shows an error.
5. Restarting the server shows cached data with no requests to GitHub.

## 10. Verified during implementation (2026-11-04)

- **Sync speed.** A full sync of 216 repos took 14 seconds, against about 4.5 minutes for repobee.
- **Token access.** The repobee token can list the org's repos and read issues through the API.
- **Same result as repobee.** The first live sync matched every count from `repobee issues list`.
