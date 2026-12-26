---
title: Choosing What to Review
description: Leave out files, drafts, branches and authors, and see which PRs DiffHarbor skips on its own.
---

DiffHarbor reviews every PR into the default branch, when it opens and on every push. `review.json` narrows or widens that.

When DiffHarbor skips a PR because of its branch or author, the status is green and the walkthrough says why. `@<bot> review` reviews it anyway. A [draft](#drafts) gets neither a status nor a walkthrough until it is ready or someone asks.

## Ignoring Files

`ignore` takes globs. A path without one takes its folder, and `!` takes paths back in:

```json
{ "ignore": ["drizzle/meta", "**/*.fixture.ts", "src/ui", "!src/ui/toast.tsx"] }
```

These files are left out of the diff that is reviewed. The agent can still open them to understand the rest, and a type check still reads the ones that changed code imports.

Lockfiles, generated files and build output are always left out. Code in `vendor/` and `third_party/` is too, unless the PR patches it by hand. If you don't want such a patched package reviewed either, add its folder to `ignore`.

## Choosing Branches

PRs into another branch than the default one are skipped. Add branches with `base_branches`:

```json
{ "base_branches": ["develop", "release/*"] }
```

## Choosing Authors

On a public repo, list the people whose PRs are reviewed without asking:

```json
{ "authors": ["alice", "bob"] }
```

A PR by anyone else is skipped, and none of its code runs until a maintainer asks for a review with `@<bot> review`. An empty list stands for nobody.

A `review.json` that doesn't load counts as one without `authors`. For a limit that always holds, set `REVIEW_AUTHORS` on the server:

```ini
REVIEW_AUTHORS=alice,bob
```

It counts for every repo. With both, an author must be in both lists.

On a server for more than one forge, name the forge of each login, as in `github:alice,forgejo:al`. The server doesn't start with a bare login there, because a stranger could have that name on the other forge. The names are `github`, `gitlab` and `forgejo`.

## Drafts

| `drafts` | When a draft is reviewed |
| --- | --- |
| `manual` (default) | When someone comments `@<bot> review`, and once it is marked ready. |
| `opt_in` | Like any PR, as soon as someone asked once. |
| `off` | Never, not even when someone asks. Its review comes once it is marked ready. |

## PRs From Bots

PRs opened by a bot account are skipped, such as those of Dependabot, Renovate, `release-please` or a coding agent. To review one, comment `@<bot> review`.

A Renovate, Dependabot or Releasaurus that runs as a normal user is recognized by its branch name or by Renovate's hidden comments in the description.
