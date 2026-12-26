---
title: How a Review Works
description: The steps from a push to posted findings, what the model reads, and what a second push reviews.
---

A review takes five steps:

1. **Diff.** When the PR opens, that is the whole PR against its merge base. On a push, it is only what changed since the last review.
2. **Context.** DiffHarbor collects what the model needs besides the diff.
3. **Review.** An agent reads the diff in a checkout of the PR and returns up to 10 findings. A second look at the diff can add 10 more.
4. **Verify.** A second, cheaper model checks each finding in the code and drops what it can't back up. See [Verification](/review/verification/).
5. **Result.** DiffHarbor posts a walkthrough, comments on the lines and a commit status.

The agent is [Pi](https://github.com/earendil-works/pi). It can read files, search and run commands in the checkout. To let more agents look for problems, see [Extra Passes](/repo/passes/).

## Context

The review gets these besides the diff:

- The output of your [checks](/repo/checks/).
- The code graph, and files that often change together in the git history.
- The PR's commit messages.
- Your [rules and skills](/repo/rules/), from the base branch.
- Your [learnings](/review/learnings/).
- The issue or [ticket](/host/tickets/) the PR names.
- Sections of your docs that mention the changed code, if you [turn that on](/repo/reference-docs/).

## What the Model Reads

The agent reads up to 60,000 characters of diff, code first. A larger PR is reviewed in parts. See [Large PRs](/repo/large-prs/).

These files are left out:

- Lockfiles, build output and binaries.
- Generated code, known by its name or a "Code generated … DO NOT EDIT" header.
- Vendored code, unless the PR patches it by hand.
- What you list in `ignore`. See [Choosing What to Review](/repo/scope/#ignoring-files).

When the same import or comment edit repeats in 3 or more files, the agent sees the first file and the names of the others.

## Pushes

After a push, DiffHarbor reviews only the files whose changed lines are different now. After a rebase or a merge of main there are none, so nothing is reviewed.

Most of a push fixes earlier findings, so new minor findings are held back:

- They are reported only on lines the push touched.
- They fold into the summary, unless the profile is `assertive`.
- A push that finds nothing else posts no review. If the PR has a report, they are listed there.

Each review has a "Prompt to fix all issues" to copy to a coding agent. Once you resolve a thread, its finding also leaves the prompts of earlier reviews.

## While It Runs

The walkthrough shows that a review is running. A newer push stops it and starts over with the new head.

When the server restarts, the walkthrough says that the review is paused, and it then runs again from the beginning. See [Queue & Parallel Jobs](/host/queue/).
