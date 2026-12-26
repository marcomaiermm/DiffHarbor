---
title: Verification
description: How each finding is checked before it is posted, what the notes in the comment mean, and which tests DiffHarbor runs for it.
---

A second, cheaper model checks every finding in the code before it is posted. This is the **verifier**, and it drops what it can't back up.

The comment shows what it found under "How this was checked". If the verifier itself fails, because of an outage for example, the findings are posted unchecked and the review's footer says "unverified".

## What the Comment Tells You

| In the comment | What it means | What to do |
| --- | --- | --- |
| "Trigger", with a caller, request, job or config | Your code reaches the failing case in normal operation today. | Start reading there. |
| "Unverified premise" | One claim can't be shown in the code, such as how an outside service behaves. The finding is at most minor and has no one-click fix. | Check that claim first. |
| "lowered" | The finding was major or critical, but no line of the code backs that, or a test for it passed. It is now minor. | Treat it as a hint. |

A minor defect that nothing in your code reaches today goes into the summary, whatever the profile.

Untrusted input counts as a trigger. A caller that someone could write one day counts only for the exported API of a library.

## Repro Tests

For up to 3 major or critical findings per review, the verifier writes a small test that fails if the finding is right. It runs once in the sandbox and is deleted.

| The test | What happens to the finding |
| --- | --- |
| fails as predicted | Its comment shows the run. |
| passes | It is lowered to minor. |
| doesn't run or build | It stays as it is. |

## Tests That Prove Nothing

When the review can name one test in the PR that should prove the change, DiffHarbor also runs it against the old code. If it passes there too, it doesn't prove the change, and you get a minor finding on the test.

## Which Tests Can Run

Both kinds work in Go, and in JavaScript and TypeScript with Vitest, Jest, `bun test` or `node --test`. The image has no Bun, so `bun test` works only where you add it.

A repro test gets 30 seconds, and a proof 2 minutes. Both follow the `tests` setting. See [Checks](/repo/checks/#tests).

## Design Findings

A [design finding](/review/findings/#design-findings) stays only if the change duplicates the code it is measured against, or departs from it. It needs no trigger.
