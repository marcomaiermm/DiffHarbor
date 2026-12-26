---
title: The Report
description: The page DiffHarbor makes for a PR, with a guide through the change, what blocks the merge and a map.
---

The **report** is a page about one PR. It says whether the PR can merge, and leads you through the change in a sensible order. The walkthrough links it.

![A stop of the guide, with its diff and a finding](/pictures/guide.webp)

On a server, you turn reports on with `REPORT_URL`. See [Serving Reports](/host/reports/). A CI job writes the report as a file. See [The CI Job](/ci/overview/).

## Three Views

- **Guide** walks you through the change in stops, with the diff of each and a sentence beside the larger hunks.
- **Report** shows whether the PR merges, a map and everything that is open.
- **Changes** has all files with their diffs.

## What Blocks the Merge

The report starts with a verdict. It considers conflicts, how far the PR is behind its base, failed CI runs and open findings.

It also reads what the description and the tickets say about the merge, such as "Merge after the API is live". With a ticket that has acceptance criteria, it compares them with the change.

Every quote on the page is word for word in its source, and every place it names exists in the code.

## The Map

The map shows the parts of the code the PR changes and what they reach, such as other systems, tables and deploys. Below it are the parts in reading order, and how they connect.

What the page says about code outside the PR comes from a search that has a limit. The page says when the search reached it. It also lists other open PRs that touch the same files.

## When There Is One

By default, a PR gets a report from 10 changed files on. Change that in `review.json`:

```json
{ "report": "always" }
```

`off` turns reports off for the repo.

`syntax_theme` sets the colors of the code, with the names of [Shiki themes](https://shiki.style/themes):

```json
{ "syntax_theme": { "light": "github-light", "dark": "github-dark" } }
```

## Versions

The report keeps a version for each head that was reviewed, up to the newest 10. Closing the PR deletes them all.

The page is read-only. You reply to findings in the PR.
