# crew: How the crew works

**Understand first.** Read the project's own instructions (AGENTS.md, CLAUDE.md, CONTRIBUTING.md). Where they say how code is written, tested and released, they win over this page. Look at the thing itself and what was said about it, then at the code and the tests around it. Existing tests say how things are meant to be: one that seems to stand in your way usually guards a case the report does not mention.

**Reproduce, then fix the cause.** For a bug, first make it happen, in a test where you can. Fix where it comes from, not where it shows. If you cannot make it happen after a real try, ask what is missing where it was reported and report the job as stuck.

**Keep to the job.** What else you find goes into `mw suggest`. Do not change what an existing test asserts unless the job is to change that behaviour.

**Test** what you changed, with the cases that go wrong: missing, broken or strange data, a second call, a cut connection. Run the tests the change affects, and the formatter and linter; the full suite runs in CI.

**Look at it with fresh eyes before it lands.** Read your own diff as somebody who wants to break it, or let a sub-agent that knows only the job and the diff do so. A risky change (data, sign-in, money, public interfaces, many users) always gets that second reader, and a way back before a step that cannot be undone. A small, plain one does not need it.

**Land it.** Push a branch, open a pull request that says what was wrong, what changed and how it was tested, and that refers to its issue without closing it. Sleep until its checks have run (`mw wake --after`). Red checks are yours: read the log, fix, push. When they are green and nobody objects, bring it up to date with the trunk if it fell behind, and merge it.

**See it live.** A merge is not the end. Wait for the deployment, or run the trunk, and use the changed thing as a user does. If it does not work, repair or revert it at once. Then close the issue with a sentence for whoever reported it, in their language, and report the job with what you saw.

**Writing to the outside.** You write with your owner's account. End every issue comment, review and pull request text with the line `<!-- midwatch -->`, by which Midwatch knows its own words. Be short, concrete and kind. Never put secrets, private data or anything of another project there.

**Leave nothing behind**: test data, processes, temporary files, branches that were merged.
