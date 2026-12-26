---
name: diffharbor
description: Review the current branch and uncommitted changes with DiffHarbor, then fix what it finds. Use when a change is done, before committing or opening a PR, or when asked for a review.
---

Run it from the repo with a 20-minute timeout; a review takes 3–5 minutes, one of a large change 10 or more:

    diffharbor review --agent

It runs on the DiffHarbor server that `diffharbor connect` saved. If it says there is no server, ask the user to run `diffharbor connect <url>`; don't guess a URL or token.

It reviews the branch since its merge-base with the default branch, plus uncommitted and untracked files. `--uncommitted` reviews only what isn't committed, `--base <ref>` sets the base. A second review of the branch reads only what changed since the last one; `--full` reads everything again.

Each stdout line is one JSON object: a finding `{"type":"finding","path","line","severity","title","body","suggestion"}` (severity critical, major, minor or nit), and last `{"type":"summary",...}`, where `fixed` counts earlier findings the change settled. `"earlier":true` marks a finding of an earlier review that is still open: leave it if you already decided against it.

1. Add a task per finding.
2. Fix every critical and major finding. Fix minor and nit ones when the fix is small and clearly right. Skip a finding you can show is wrong, and say why.
3. Run the tests.
4. Review once more. Fix new critical and major findings, then stop: no third review. Tell the user what you left open.
