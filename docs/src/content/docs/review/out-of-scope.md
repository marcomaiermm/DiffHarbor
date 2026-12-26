---
title: Out of Scope
description: Real defects the PR didn't cause are listed in the walkthrough, and the bot opens an issue for them when you ask.
---

A real defect that the PR neither causes nor has to fix isn't held against it. The walkthrough lists it under **Out of scope** and offers to open an issue.

Such a defect is verified like any finding, but gets no thread and doesn't change the status or the merge risk. There are at most 3 per review and 6 per PR.

## Opening an Issue

You can ask for the issue in three ways:

- Tick its box in the walkthrough.
- Comment `@<bot> issue 1`, with its number.
- Say so in a finding's thread, such as "out of scope, open an issue".

You need write access to the repo. On GitLab, only maintainers and owners can tick the box.

## Where It Goes

The first of these that applies gets the issue:

1. The project of the PR's own ticket, in itsaplan or Linear.
2. The project in `tickets` of `review.json`, if it lists only one.
3. The repo's own issues.

When the tracker can't be reached or refuses, the issue goes to the repo instead. The walkthrough links it.

If the repo takes no issues either, the bot answers with the title and the text to copy. That happens when issues are off, or when the bot lacks the permission.

## The Template

The issue follows `issue_template` of `review.json`, a file on the base branch. Without it, the bot picks the fitting one of the repo's issue templates.

Without any template, it writes a short task with the parts Problem, Reproduction, Outcome, Notes and Done when.

## Turning It Off

| `follow_ups` | What happens |
| --- | --- |
| unset | The walkthrough lists them and opens an issue when you ask. |
| `text` | The bot only writes the text for you to copy. |
| `off` | Nothing is reported. |

With `"tickets": []`, the bot also only writes the text.

A [CI job](/ci/overview/) can't open issues. Its walkthrough holds the text to copy.
