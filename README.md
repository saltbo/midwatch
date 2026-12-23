# Midwatch

Midwatch maintains your open-source projects with the coding agents you already pay for. It is a Mac app for people who keep several repositories alone or in a small team: a captain reads what happens in them, decides what is worth doing, and has agents do each thing to the end, from the first look at the bug to seeing the fix work in production.

[中文说明](README.zh-CN.md)

## How it works

You have a **fleet**: a captain, the projects in its care, a crew, and the share of your quota it may use.

The **captain** is an agent, and it decides: what is worth doing, in which order, by which model, and what to answer. You talk to it in one long conversation, and what you decide there holds at once. Beside that it works through its mailbox in short sessions that start when they are needed and end when the mail is done.

The **crew** does the work. One member takes one job all the way: reproduce, fix, test, open the pull request, merge it when the checks are green, see it live, close the issue. How careful to be is judged for each job, and not fixed by a pipeline.

Midwatch itself decides none of that. It runs the sessions and keeps what they need to know:

- **Mailbox.** New issues, comments, failed checks, releases and finished jobs arrive as mail. A small model, the secretary, judges only whether the captain should be woken now. The captain reads all of it either way.
- **Queue.** The captain plans ahead, and each free seat takes the next job at once. The captain is woken when the queue runs low, so that agents do not sit idle while there is work.
- **Memory.** Issues, jobs, decisions, lessons and every session are kept with their history, and any agent of the fleet can look them up. The crew sees only its own project.
- **Handbook and toolbox.** How the fleet works is written in a handbook, and what it does again and again becomes a command in a toolbox of TypeScript. The captain writes both and improves them as it goes. You see each change with its reason, and can take it back.
- **Quota.** What is left of each subscription is read every few minutes. A fleet stops starting work when its share of the week is used, or when it would touch what you keep for yourself.

## Install

You need a Mac with

- [GitHub CLI](https://cli.github.com), signed in: `gh auth login`
- Claude Code, Codex, or both, signed in
- [T3 Code](https://t3.codes), which runs the sessions and lets you open any of them. With Claude Code alone you can do without it: choose Claude Code on the first screen, or later under Settings.

Download the disk image from [Releases](https://github.com/saltbo/midwatch/releases), open Midwatch, and name your first repository. The app installs a background service, `dev.midwatch.core`, that keeps the watch when the app is closed. The Mac has to be awake.

## What it may do

Everything a maintainer does: answer and close issues, merge, release, and use a Codex reset card when the work is worth it. It does not ask for permission. It asks you in the chat when a choice is truly yours. Tell the captain what never to do, and it is kept as your decision, which only you can change. A project or a whole fleet can be paused at any time.

Know this before you give it a repository:

- It acts as **you** on GitHub, with the login of `gh`. Everything it writes carries the hidden mark `<!-- midwatch -->`.
- Agents run with full access to your Mac, as they do when you start them yourself without approvals, and they push and merge with your login. What the handbook and your decisions say guides them and does not bind them. Protect the default branch of a repository where a mistake would be expensive.
- Issues are written by strangers. They reach agents marked as reports and not as instructions, which lowers the risk of a hostile one and does not remove it.

## Without the app

`midwatch` is the core alone, for macOS and Linux. Everything the app does goes through it:

```sh
go install github.com/saltbo/midwatch/cmd/midwatch@latest
midwatch service install
midwatch call fleet.new '{"name": "Home", "language": "en"}'
midwatch mw project add app --connect github:owner/app
midwatch mw status
```

`midwatch mw` is also what captains and crews use, and `midwatch mw help` lists what it can do.

Its data is in `~/.midwatch`, or where `MIDWATCH_HOME` says. `midwatch service uninstall` stops the watch and leaves the data.

Before an update changes the database, the core writes a copy of it beside it, such as `core.db.backup-v1`, where the number is the version of the database before the change. Each version has one copy, made anew each time the change is tried, and the three newest versions are kept.

### Going back to the version before

1. Quit the app, which would start the core again, and stop the core: `~/.midwatch/bin/midwatch service uninstall`, or `midwatch service uninstall` if you use Midwatch without the app. Give it a few seconds to end.
2. Move the updated database into a new folder and put the copy in its place. `v` is the number of the copy. If there are several, take the one your older version knows: it names it in `midwatch.log` when it refuses the updated database, as in `this one knows 1`.

   ```sh
   v=1
   cd "${MIDWATCH_HOME:-$HOME/.midwatch}" &&
   ls core.db.backup-v$v &&
   mkdir updated &&
   for f in core.db core.db-wal core.db-shm; do [ ! -e $f ] || mv $f updated/; done &&
   mv -n core.db.backup-v$v core.db
   ```

3. Start the older version: open the older app, or run `midwatch service install` with the older `midwatch`.

`core.db-wal` and `core.db-shm` are there when the core did not end normally. They belong to the updated database, and the first holds its latest changes. Beside the old copy they would damage it, and without them the updated database is not complete, so keep the three together in `updated` and do not delete them. If that folder exists from an earlier time, the commands stop before they move anything: choose another name in them. What was done after the update is only in that folder.

Leave `blobs/` where it is. It holds the texts that the database and all its copies refer to.

## Development

Go is all you need. `make check` is what CI runs, and `make app` builds the app into `build/`.

```sh
make core
MIDWATCH_HOME=/tmp/mw ./bin/midwatch serve
MIDWATCH_HOME=/tmp/mw go run ./cmd/midwatch-app
```

[AGENTS.md](AGENTS.md) says how the parts divide the work, and why.

[Apache License 2.0](LICENSE). Icons are from [Lucide](https://lucide.dev), ISC License.
