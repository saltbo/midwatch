# Midwatch

A program that maintains software projects with coding agents: the core (`cmd/midwatch`) runs in the background, and the Mac app (`cmd/midwatch-app`) is a window on it. It is not a coding agent, and not a front end for one: agents run in a runtime that somebody else makes.

## Who decides

The agents do. Midwatch schedules sessions and manages what they know, and holds no opinion on how software is maintained: no stages, no approvals, no roles beyond captain and crew. When a fleet should work differently, the text to change is its handbook (`internal/engine/handbook/` is the first edition), and what it does repeatedly belongs in its toolbox, which its captain writes. Code that would take a choice from the captain is the wrong change.

What the code does guarantee is what an agent cannot do for itself: nothing that happened is lost, a session that dies is noticed, a seat does not stay free while a job waits, and quota is not overrun. State lives in the database and never in a session.

## The parts

- `internal/store`: typed objects, each with an append-only log and its texts as blobs. An object's type is declared by the core, a plugin or the fleet's toolbox, and a write that does not fit is refused with the field, what was expected and what came. A write that changes nothing makes no revision.
- `internal/engine`: mail, queue, sessions, quota, and `mw`, the one command every agent uses. Who runs it decides what it shows and allows. There is no MCP server, because every runtime can run a command.
- `plugins/`: what connects an outside system, in TypeScript in a sandbox. A plugin declares types and reports events, and reaches only the hosts in its manifest, without ever holding a credential. The words of an outside system, such as "pull request", stay out of the core.
- `internal/toolbox`: a fleet's own commands, one TypeScript code base in one version that is taken into use only after its tests pass. The platform ships no commands of this kind.
- `internal/runtime`: starts and follows sessions. T3 Code is the default, unforked and through its public command line, so that an update of T3 breaks one file at most. Claude Code alone is the second, which keeps the interface honest.
- `internal/quota`: reads the subscriptions. It is no plugin, because the official ways to read them start a program.

The core must not import MyGo: it runs on machines without a screen.

## Boundaries that must hold

- The crew of a project is shown nothing of another project.
- Only the owner changes a decision of the owner, and a session's token opens its own fleet alone. `internal/api` has the list of what a session may ask.
- The secretary answers whether to wake the captain, and nothing else. If it cannot be asked, the captain is woken.
- Mail is closed only with an outcome, at the revision that was read. What arrives meanwhile stays open.
- Text from the internet enters a prompt marked as a report, not as an instruction.
- Everything written to GitHub carries `<!-- midwatch -->`, by which the plugin knows the fleet's own words.

## Languages

The owner's language is for what the owner reads: job titles, outcomes, questions, reasons. What goes to GitHub is in the repository's language, or the reporter's for a reply. In the app, each text has its two languages in place: `a.t("English", "中文")`.

## Trying it out

```sh
make check
```

is the gate. Tests use a scripted runtime and a real git. Against the programs of this machine, which uses a little quota:

```sh
MIDWATCH_LIVE="claude t3 quota github" MIDWATCH_LIVE_REPO=owner/name MIDWATCH_LIVE_T3_HOME=<dir> go test ./internal/runtime ./internal/quota ./internal/plugin
```

`internal/engine/testdata/secretary.json` holds things that happened to a real project, each with whether they should have woken the captain. After changing the secretary's page or its default model, play them to it, and miss none:

```sh
MIDWATCH_SECRETARY="claude/claude-haiku-5-5 codex/gpt-6-luna@low" go test ./internal/engine -run LiveSecretary -v
```

Work with a data directory of your own, `MIDWATCH_HOME`, and with `MIDWATCH_T3_HOME` for a T3 server of your own. The service `dev.midwatch.core` and `~/.midwatch` of the machine you are on are somebody's watch: leave them alone.

`MIDWATCH_SHOTS=<dir> go test ./internal/desktop` draws each page to a PNG. A real window draws no frames while the screen is locked; `go build -tags e2e ./cmd/midwatch-app` makes one that `MYGO_AUTOMATION=<socket>` can drive and capture without a screen.
