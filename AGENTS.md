# Midwatch

A program that maintains software projects with coding agents: the core (`cmd/midwatch`) runs in the background, and the Mac app (`cmd/midwatch-app`) is a window on it. It is not a coding agent, and not a front end for one: agents run in a runtime that somebody else makes.

## What decides, and what carries

Code decides whatever has one right answer: when to look, what was seen before, what waits for what, whether a merge is allowed. An agent decides only what needs judgment, in a session with one question, and answers with one JSON object. Its answer is checked before anything acts on it. When a rule can be code, it does not go into a prompt.

State lives in the core's database, and never in a session. A session can be lost, limited or cut off at any time, and the core starts it again or goes on without it.

## The parts that can be replaced

- A **runtime** (`internal/runtime`) runs sessions. T3 Code is the default, unforked and through its public command line, so that an update of T3 breaks one file at most. Claude Code alone is the second, which keeps the interface honest. A runtime knows nothing of tasks or projects.
- A **plugin** (`plugins/`) is TypeScript in a sandbox that reports events and performs actions. It reaches only the hosts in its manifest and never holds a credential. Whether an action is allowed is decided by the core.
- Quota is read in `internal/quota` and not in plugins, because the official ways to read it start a program.

The core must not import MyGo: it runs on machines without a screen.

## Boundaries that must hold

- A project's sessions are given nothing of another project.
- A captain's token opens its own fleet, and no approval, share or permission. `internal/api` has the two lists of what each may ask.
- What is merged is the commit that was reviewed and, where the user decides, the one they approved. A pull request that changed goes back to review and its approval is withdrawn.
- Text from the internet enters a prompt inside `<report>`.
- Everything written to GitHub carries `<!-- midwatch -->`, by which the watch leaves it alone.

## Languages

The owner's language is for what the owner reads: task titles, summaries, questions, reasons. What goes to GitHub is in the repository's language, or the reporter's for a reply. In the app, each text has its two languages in place: `a.t("English", "中文")`.

## Trying it out

```sh
make check
```

is the gate. Tests use a scripted runtime and a real git. Against the programs of this machine, which uses a little quota:

```sh
MIDWATCH_LIVE="claude t3 quota github" MIDWATCH_LIVE_REPO=owner/name MIDWATCH_LIVE_T3_HOME=<dir> go test ./internal/runtime ./internal/quota ./internal/plugin
```

Work with a data directory of your own, `MIDWATCH_HOME`, and with `MIDWATCH_T3_HOME` for a T3 server of your own. The service `dev.midwatch.core` and `~/.midwatch` of the machine you are on are somebody's watch: leave them alone.

`MIDWATCH_SHOTS=<dir> go test ./internal/desktop` draws each page to a PNG. A real window draws no frames while the screen is locked; `go build -tags e2e ./cmd/midwatch-app` makes one that `MYGO_AUTOMATION=<socket>` can drive and capture without a screen.
