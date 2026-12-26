---
title: Learnings
description: How the bot remembers your corrections and the findings you declined, and how to make it forget them.
---

A **learning** is a rule the bot saved from what you told it. When a maintainer corrects it or states a convention, it follows that in the next reviews.

```text
We never check the error of Close on a file we only read.
```

The bot saves the rule with its reason, the PR and the date. It leaves out what it already knows and what holds only for now.

## Listing and Forgetting

Ask for the list in any PR:

```text
@<bot> learnings
```

Drop a rule by a part of its text, at least 4 characters long:

```text
@<bot> forget error of Close
```

A learning belongs to the repo, or to its owner and then holds in all the owner's repos. Only owners and members can drop the owner's.

## How Many Count

DiffHarbor keeps the newest 100 per repo and per owner. A review follows the newest 30 of each. A newer rule wins over an older one it contradicts.

Change that in `review.json`:

```json
{ "learnings": { "max": 50, "max_age_days": 180 } }
```

`max` is at most 100, and `0` turns learnings off. Both settings only hide learnings, so you can raise them again.

## Declined Findings

A **declined finding** is one you decided not to fix. DiffHarbor doesn't report the same point on that code again, unless the change makes it newly wrong.

When a PR closes, an unfixed finding becomes a declined one in two cases:

- Someone who can push gave it a 👎.
- Someone who can push said in the thread that it is intended, unlikely or wrong. That reason is kept.

Resolving a thread alone doesn't decline the finding.

DiffHarbor keeps the newest 20 per repo, apart from the learnings. `@<bot> learnings` lists them, and `@<bot> forget` drops them.

To only count them, for [your statistics](/host/stats/), turn this off:

```json
{ "learnings": { "outcomes": false } }
```

## Rules or Learnings

Learnings live on your server, and only DiffHarbor follows them. What the whole team should know belongs in the repo. See [Rules & Skills](/repo/rules/).
