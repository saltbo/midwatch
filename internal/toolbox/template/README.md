# The toolbox

The commands of this fleet, written and kept by its captain in TypeScript. Everyone aboard runs them as `mw <name> …`.

- `commands/` holds one file for each command. `commands/pr/land.ts` is `mw pr land`, and exports it as its default.
- `lib/` holds what commands share.
- `tests/` holds the tests. `mw toolbox publish` runs them, and a failure keeps the last version in use.
- `types.json` declares the fleet's own kinds of objects, whose names begin with `own/`.
- `midwatch.ts` is the module `"midwatch"`, for reading only: what a command can use, and how it is described.

```ts
import { command, sh, quote } from "midwatch";

export default command({
  summary: "Say where a pull request stands: checks, conflicts, open reviews.",
  args: { number: { type: "int", required: true, summary: "the pull request" } },
  returns: "one line, beginning with ready, waiting or blocked",
  run({ number }) {
    const pr = JSON.parse(sh(`gh pr view ${quote(number)} --json mergeable,statusCheckRollup`).stdout);
    return pr.mergeable === "CONFLICTING" ? "blocked: it conflicts with the trunk" : "ready";
  },
});
```

Types are not checked, only removed, and `enum` is not available. A command runs in the folder it is called from, with the caller's rights. `fetch` works.
