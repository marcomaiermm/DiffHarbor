---
title: Large PRs
description: How a PR of more than 60,000 characters is reviewed in parts, what that costs, and how to suggest a split.
---

DiffHarbor reviews a diff of more than 60,000 characters in parts, and merges the findings into one review. Each part costs about as much as one normal review.

Each part also knows what connects it to the others, so the review can report a change in one part that breaks code in another.

## Choosing When

| `large_pr` | What happens |
| --- | --- |
| `all` (default) | Large PRs are always reviewed in parts. |
| `ask` | Code is reviewed up to the limit. The rest waits until someone asks. |
| `off` | Code is reviewed up to the limit, and never in parts. |

With `ask`, comment `@<bot> review all`. On GitHub and Forgejo, you can tick a box in the walkthrough instead. Later pushes to that PR are then reviewed in parts too.

## Limiting the Cost

`max_parts` sets how many parts there are at most. The default is 4, and you can go up to 8. Files that fit in no part aren't reviewed.

With `"auto"`, there are as many parts as the diff needs, up to 32:

```json
{ "max_parts": "auto" }
```

A diff of 1 MB takes about 17 parts and so costs about as much as 17 reviews. Two parts run at a time, and other reviews may wait until they are done. A review ends after 9 hours at the latest, and 32 parts hold about 1.9 MB.

## Suggesting a Split

DiffHarbor can suggest how to split a large PR into PRs that merge on their own. This is off by default. Turn it on with a number of changed lines, of files, or both:

```json
{ "suggest_split": { "lines": 300, "files": 20 } }
```

One of the two is enough. A PR with 400 lines in 3 files gets a suggestion, and so does one with 100 lines in 25 files.

Only code counts, because thorough tests are no reason to split. To count more, name the classes:

| Class | Files |
| --- | --- |
| `code` | Code. The default. |
| `test` | Tests. |
| `data` | JSON, YAML, TOML, CSV and XML. |
| `bulk` | Stylesheets, notebooks, translations and seeds. |
| `doc` | Docs. |

`skip` leaves out files by glob, and `!` counts a file whatever its class:

```json
{
  "suggest_split": {
    "lines": 300,
    "count": ["code", "test"],
    "skip": ["migrations/**", "!deploy/**/*.yaml"]
  }
}
```

Lockfiles and generated, ignored or deleted files never count.
