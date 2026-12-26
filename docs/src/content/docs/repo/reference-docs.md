---
title: Your Docs & Wiki
description: Let the review read the parts of your docs and wiki that mention the changed code, so it notices when they become wrong.
---

DiffHarbor can look up what your docs say about the code a PR changes. If the change makes them wrong, you get a minor finding with a link to the section.

For example, a PR raises `REFUND_WINDOW_DAYS` from 14 to 30, but the wiki still says 14 days. The finding on that line names the page, so you can fix both together.

This is off by default. Turn it on in `review.json`, with a glob of changed files and the **knowledge sources** to ask:

```json
{
  "knowledge": {
    "**": ["docs"],
    "internal/refund/**": ["wiki", "docs:docs/refunds.md"]
  }
}
```

## Sources

| Source | What it reads |
| --- | --- |
| `docs` | The Markdown files of the repo. |
| `wiki` | The repo's wiki, up to 100 pages on GitLab and 50 on Forgejo. GitHub doesn't let an App read wikis. |
| `linear` | Documents in Linear. Your server's admin has to allow it. |
| another name | A service of your own that your server's admin set up. |

`docs` reads up to 300 files of 256 KB. It leaves out files the PR changes, changelogs, and hidden, vendored and test data folders.

After a colon, you name a page that the review should look at first, such as `linear:<doc-id>`. That can be a page or a section of it, as in `docs:docs/refunds.md#window`, but not a folder.

For `linear` and your own services, see [Knowledge Sources](/host/knowledge/).

## What Gets Found

DiffHarbor looks for sections that contain a name from the changed lines as a whole word:

- Config keys, such as `REFUND_WINDOW_DAYS`.
- Functions and types with more than one word in their name, such as `refundOrder`.
- The paths of the changed files.

It also finds a page that the PR, a commit or the ticket links to.

The review gets up to 8,000 characters. Pages you named or linked come first, then the sections with the most names.

## Who Can Use It

Only PRs from the repo itself read docs, never those from a fork.

On a public repo, and on an internal one on GitLab, it is off even with `knowledge`, because a finding can quote the docs where everyone reads it. Allow it with:

```json
{ "knowledge_public": true }
```

:::caution
DiffHarbor doesn't remove secrets from docs. Whoever can write there can reach the model, and a finding can bring the text into the PR's comments.
:::

## Debugging

The report lists the sections that were read. The server logs one line per review:

```text
acme/api#12 knowledge: docs, linear: 9 sections returned, 3 kept, 4120 chars
```

If nothing is kept for weeks, the docs rarely name the code. Point the code's glob at the page that describes it, such as `"internal/refund/**": ["docs:docs/refunds.md"]`.
