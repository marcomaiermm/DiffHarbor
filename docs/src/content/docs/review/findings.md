---
title: Findings
description: Severities, which findings become a thread, how to choose a profile, and what the merge risk score means.
---

A **finding** is one problem in the change, with its place in the code. On its line in the PR, it reads like this:

> **🟠 Major**
>
> **A failed charge still saves the order**
>
> `Place` returns the charge's error, but the caller has already saved the order by then. The customer gets an order that was never paid. Charge before `save`.
>
> 🔎 How this was checked
>
> 🤖 Prompt for AI Agents

The last two lines open on a click. Where a fix fits, the comment also has a suggestion you can commit. The first line is one of four severities:

| Severity | What it stands for |
| --- | --- |
| Critical, major, minor | A defect. |
| Trivial, called `nit` in settings | Naming, readability, a dead branch, or an idiom of the codebase the change ignores. |

A review reports at most 5 nits per pass, and never one in place of a defect.

## Inline and Folded

An **inline** finding is a comment on its line, with a thread you can reply in. A **folded** one is listed in the review's summary, without a thread.

A folded finding is still in the prompt for coding agents, and a later review of the file may report it again.

All critical and major findings are posted inline, however many there are. Minor ones and nits fill up what is left of 5.

These fold under every profile:

- A finding outside the diff.
- A minor finding or nit beyond the limit of 5.
- A minor defect that nothing reaches in normal operation. See [Verification](/review/verification/).

A new finding within 5 lines of an existing thread isn't posted at all, because it is most often the same one again.

## Choosing a Profile

The **profile** decides which findings are inline. Set it in `review.json`:

```json
{ "profile": "quiet" }
```

| Profile | Inline | Folded |
| --- | --- | --- |
| `quiet` | critical, major | minor, nits |
| `chill` (default) | critical, major, minor | nits |
| `assertive` | everything | nothing |

On a push, `chill` folds minor findings too. Otherwise the edge cases of each fix would open the next round of threads.

To drop findings instead of folding them, set `min_severity` to `minor`, `major` or `critical`. What is below it is posted nowhere, so `minor` drops the nits.

## Who Sets the Profile

A profile can be set in four places. The first of these wins:

1. The comment that asks for the review, such as `@<bot> review quiet`. It counts for that review only.
2. The PR's description.
3. `packages` in `review.json`, by path.
4. `profile` in `review.json`.

In the description, write `review: quiet` on a line of its own. A ticked box counts too, so a PR template can offer all three:

```markdown
- [ ] review: quiet
- [x] review: chill
- [ ] review: assertive
```

The review's footer names a profile that came from the comment or the description.

## Design Findings

A **design finding** is about structure, not a defect. It names a helper built a second time, a simpler structure, or one that departs from how the repo solves the same problem.

There are at most 2 per pass, always minor. Each names the existing code or the rule it is measured against. The review has no opinions of its own on structure, so write yours into [your rules](/repo/rules/).

`design` in `review.json` places them, whatever the profile: `inline`, `summary` or `off`. On a push, `inline` still folds them unless the profile is `assertive`.

## Merge Risk

The walkthrough shows a score from 0 to 5, which DiffHarbor computes from what is still open:

| Score | Open | Color |
| --- | --- | --- |
| 0 | nothing | green |
| 1 | only nits | green |
| 2 | a minor finding | yellow |
| 3 | one major finding | yellow |
| 4 | two major findings, or failing tests | red |
| 5 | a critical finding | red |

Open findings from earlier reviews count too. A folded finding counts as a nit, whatever its severity.

## The Commit Status

The status `diffharbor` includes the score where it fits. With a report, it shows the report's verdict instead, such as "Waits · 3 open items".

By default the status never fails, so it can't block a merge or turn a GitLab pipeline red. Its text still says what is wrong.

To let it fail, set `allow_failure`:

```json
{ "allow_failure": false }
```

What then fails it depends on whether the PR gets a [report](/review/report/):

| What happened | Without a report | With a report |
| --- | --- | --- |
| The review failed or was stopped | fails | fails |
| Files were left unreviewed | fails | passes, listed as open |
| The PR conflicts with its base branch | passes | fails |
| Tests or a build failed in DiffHarbor's own run | passes | fails |

Open findings never fail the status, and neither do failed runs of your own CI.

By default, only PRs with 10 or more changed files get a report. To use the status as a required check, set `"report": "always"` too. A server also needs [`REPORT_URL`](/host/reports/).
