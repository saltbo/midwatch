# Midwatch

Midwatch maintains your open-source projects with the coding agents you already pay for. It is a Mac app for people who keep several repositories alone or in a small team: it watches issues and CI, has agents fix what is broken, has another agent review the fix, asks you before it merges, and then checks that the change works.

[中文说明](README.zh-CN.md)

## How it works

You have a **fleet**: a captain, the projects in its care, and the share of your quota it may use. The captain is an agent you talk to. You tell it what a project is for and what must never be touched, and it sets the course: what is worth doing, in which order, on which provider.

The rest is a program that starts a session for each piece of work and carries the result on:

1. The **watch** looks at each repository every few minutes. A new issue, a new comment or a broken trunk is judged by a session that knows this project. It answers, closes, makes a task, or asks the captain.
2. A **work** session builds the change in a worktree of its own. Midwatch pushes it and opens the pull request.
3. A **review** session, on another provider where you have two, tries to break it. What it finds goes back to the session that wrote the change.
4. When CI is green and the review accepts, the merge waits for **you**, in the app and as a notification.
5. After the merge, a **verify** session uses the product and says whether the change works. Only then is the issue closed.

Projects are kept apart: no session of one project sees another's issues, rules or lessons.

Midwatch reads what is left of each subscription every five minutes. A fleet stops starting work when its share of the week is used, or when it would touch what you keep for yourself. The captain hears of a limit that is reset early or runs low, and changes how the fleet works; you see each change and can take it back.

## Install

You need a Mac with

- [GitHub CLI](https://cli.github.com), signed in: `gh auth login`
- Claude Code, Codex, or both, signed in
- [T3 Code](https://t3.codes), which runs the sessions and lets you open any of them. With Claude Code alone you can do without it: choose Claude Code under Settings.

Download the disk image from [Releases](https://github.com/saltbo/midwatch/releases), open Midwatch, and name your first repository. The app installs a background service, `dev.midwatch.core`, that keeps the watch when the app is closed. The Mac has to be awake.

## What it may do

By default Midwatch replies to issues and opens pull requests on its own, and asks before it merges, releases or spends a Codex reset card. All but the card can be changed for each project. What was open before Midwatch joined it answers only with your approval. A project or a whole fleet can be paused at any time.

Know this before you give it a repository:

- It acts as **you** on GitHub, with the login of `gh`. Everything it writes carries the hidden mark `<!-- midwatch -->`.
- Agents run with full access to your Mac, as they do when you start them yourself without approvals. Midwatch tells them not to push, merge or release, and merges only the commit that was reviewed, but it cannot stop a session from using your login. Protect the default branch of a repository where that matters.
- Issues are written by strangers. They reach agents marked as reports and not as instructions, which lowers the risk of a hostile one and does not remove it.

## Without the app

`midwatch` is the core alone, for macOS and Linux. Everything the app does goes through it:

```sh
go install github.com/saltbo/midwatch/cmd/midwatch@latest
midwatch service install
midwatch call fleet.new '{"name": "Home", "language": "en"}'
midwatch call project.new '{"fleet": 1, "name": "app", "repos": ["owner/app"]}'
midwatch status
```

Its data is in `~/.midwatch`, or where `MIDWATCH_HOME` says. `midwatch service uninstall` stops the watch and leaves the data.

## Development

Go is all you need. `make check` is what CI runs, and `make app` builds the app into `build/`.

```sh
make core
MIDWATCH_HOME=/tmp/mw ./bin/midwatch serve
MIDWATCH_HOME=/tmp/mw go run ./cmd/midwatch-app
```

[AGENTS.md](AGENTS.md) says how the parts divide the work, and why.

[Apache License 2.0](LICENSE). Icons are from [Lucide](https://lucide.dev), ISC License.
