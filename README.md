# INDA grading dashboard

See every student's grade on every INDA task in one grid. It shows who has passed, who has a komp, who has answered your feedback and who is overdue.

It runs on your own Mac and only reads from KTH GitHub. It can't create, change or close anything there.

## What you need

- A Mac
- [Go](https://go.dev/dl/) 1.27.2 or newer (`brew install go`)
- [Repobee](https://repobee.org) set up for `INDA-26` on KTH GitHub, since the dashboard uses its config and token
- A text file with your students' KTH ids, one per line

## Set it up

**1. Create your settings file.** Run this in the project folder:

```sh
make settings
open -e ~/.config/inda-dashboard/settings.json
```

**2. Fill it in.** Add your KTH GitHub login and the full path to your student list. The path can start with `~/`.

```json
{
  "teachers": ["your-login"],
  "students_file": "~/inda/students.txt"
}
```

`teachers` lets the dashboard tell a teacher's comments from a student's. If others also comment on your students' komps, add their logins too, separated by commas.

The file is outside the project, so updating the project never touches it.

**3. Build and start it.**

```sh
make build
./inda-dashboard
```

Your browser opens http://127.0.0.1:4748. Press **Sync** to fetch the grades for the first time. Stop the dashboard with Ctrl-C.

## Read the grid

Each row is a student and each column is a task. Hover over a cell for details, or click it to open the issue on GitHub.

| Cell | Meaning |
|---|---|
| Green | Pass |
| Yellow | Komp |
| Yellow, blue border | Komp, and the student has answered: your turn |
| Yellow, dark border (white in dark mode) | Komp, and a week has passed without an answer |
| Red | Fail |
| Grey with `!` | Needs fixing: all grading issues are closed, or more than one is open |
| Empty | No grade yet, or the student has no repo |

Grades come from issues titled exactly `Pass`, `Komp` or `Fail`. Upper or lower case doesn't matter.

## Update the grades

The dashboard only contacts GitHub when you press **Sync**. Between syncs it shows what it saved last time.

- **Sync** is the everyday button. It updates tasks that already have grades and skips cells that are already Pass.
- **Sync ungraded tasks**, in the dropdown, is for when grading of a new task has started.
- **Sync all**, also in the dropdown, checks everything. Use it if a grade looks wrong.

## Keep it running

You can have the dashboard start by itself when you log in. Finish the setup above first, then stop any copy you started by hand and run:

```sh
make install-agent
```

It is then always at http://127.0.0.1:4748. After changing the code, run `make install` to rebuild and restart it. To remove it, run `make uninstall-agent`.

## If something goes wrong

| Problem | Fix |
|---|---|
| "couldn't read the repobee config" | Set up repobee first. The file should be at `~/Library/Application Support/repobee/config.ini`. |
| "Settings problem" | The message says what to fix in your settings file. You don't need to restart. |
| "couldn't read the student list" | Check `students_file` in your settings, then sync again. |
| "GitHub rejected the token" | Your repobee token is wrong or has expired. Replace it in the repobee config. |
| "couldn't reach gits-15.sys.kth.se" | Check that your network can reach KTH. |
| Your own comments count as answers | Check `teachers` in your settings. |
| A code change doesn't show up | An old copy may still be running. Stop it, or run `make install` if you use autostart. |

With autostart on, the log is at `~/.cache/inda-dashboard/dashboard.log`.

## Privacy

The dashboard is only reachable from your own computer. Grades are saved in `~/.cache/inda-dashboard/cache.json`, outside this folder, so they don't end up in git.

Keep your student list outside this folder too.

## Change it

[`AGENTS.md`](AGENTS.md) explains the code and its rules, and is a good file to point an AI agent at. [`SPEC.md`](SPEC.md) describes exactly how everything should behave.
