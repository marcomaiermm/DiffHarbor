---
title: Routes
description: Review some PRs with other models or more passes, chosen by path or by a condition on the change.
---

A **route** gives some PRs other models or passes. Write them in `review.yaml`:

```yaml
routes:
  - name: sign-in
    paths: ["**/auth/**", "**/session/**"]
    review_model: anthropic/claude-opus-5-5:high
    passes: 2

  - name: large migration
    when: touches("**/*.sql") && lines > 200
    passes:
      - {}
      - focus: data

  - name: docs
    when: only(["**/*.md", "docs/**"]) && !risky
    review_model: openai/gpt-6-luna:low
```

DiffHarbor goes through the list from the top and takes the first route that fits. The review's footer names it. A PR that fits none is reviewed as usual.

## Options

| Key | Meaning |
| --- | --- |
| `name` | Required, and each only once. Up to 40 letters, digits, spaces, dots, slashes and hyphens, with a letter or digit first. |
| `paths` | Globs of changed files. One file that matches is enough. |
| `when` | A [condition](#conditions). |
| `review_model`, `verify_model` | The [models](/host/models/#choosing-models). |
| `passes` | `1` to `3` passes on the review model, or a list as in [Extra Passes](/repo/passes/). |

A route needs `paths`, `when` or both. With both, both have to hold. What a route leaves out stays as in the rest of `review.yaml`.

## Conditions

A condition is an expression in [CEL](https://cel.dev) that is true or false. It can read these:

| Name | Meaning |
| --- | --- |
| `touches(glob)` | Whether at least one changed file matches. |
| `only(glob)` | Whether all changed files match. |
| `lines` | The number of changed lines that the review reads. |
| `risky` | Whether DiffHarbor rates the PR [risky](/repo/passes/#risky-prs). |
| `risk` | The rating itself: `"low"`, `"sensitive"` or `"risky"`. |
| `files` | The changed files, each with `path`, `from`, `added`, `removed` and `deleted`. `from` is the old path of a renamed file. |
| `pr.author` | The login of the PR's author. |
| `pr.base` | The branch the PR goes into. |
| `pr.draft`, `pr.fork` | Whether the PR is a draft, and whether it comes from a fork. |

`touches` and `only` take one glob or a list of them. Combine conditions with `&&`, `||` and `!`. A long one can go over several lines:

```yaml
when: |
  pr.fork
    || files.exists(f, f.deleted && f.path.startsWith("api/"))
    || files.size() > 50
```

The title, the description and the PR's own branch are missing on purpose, because an author could choose a weaker review with them.

## Weaker Reviews

Use `only` for a route with a cheaper model. With `paths` or `touches`, one changed README would give the cheaper model to all the code in the same PR.

Put the strict routes first, because the first one that fits wins.

## What Counts as Changed

A renamed file counts with its old and its new path. Moving a file out of `auth/` still touches `auth/`, and `only` needs both paths to match.

These count too, although the review doesn't read them:

- Deleted files.
- Files that were only moved, and binary or empty ones.
- Files left out because the PR is too large, or because they repeat an edit of another file.
- Files with a header that says they are generated. An author can write that header into any file.

Their lines don't count in `lines`. `added` and `removed` are those of the whole file in the PR, also when the review reads only a part of it.

After a push, a file with changed lines counts only if the push changed it. Deleted, moved, binary and empty files always count. A later review can therefore take another route than the first one. `risk` and `risky` always rate the whole PR.

Files in `ignore` don't count, unless the PR deletes them or moves them there from a path that isn't ignored. Lockfiles, vendored packages and files with a generated file's name, like `*.pb.go` or `dist/`, don't count either, unless they were moved there, deleted or have no changed lines.

A review in the [terminal](/terminal/cli/) has no PR. There, `pr.author` and `pr.base` are empty, and `pr.draft` and `pr.fork` are false.

## Models the Server Sets

When the server sets `REVIEW_MODEL`, a route's `review_model` and the models of its passes count only if `ROUTE_MODELS` lists them. `VERIFY_MODEL` does the same for `verify_model` alone.

Without that, the PR gets the model it would have without the route, and the footer says so. With a number in `passes`, every pass uses that review model. In a list, an extra pass whose model isn't allowed, or that names none, takes the cheaper model of that provider. The number of passes and their `focus` still come from the route.

[Model inversion](/host/models/#model-inversion) never replaces a route's `review_model`.

## Debugging

A mistake in a route, such as an unknown key or name, keeps the whole `review.yaml` from loading. The defaults then apply, and the footer names the mistake. A PR that changes the file already shows it in the walkthrough, before the merge.

In the terminal, the review stops with the mistake instead.

Some conditions fail only on a certain PR, such as `files[9].path` on a PR with 3 files. The review then fails instead of skipping the route, because the route may be there for sensitive code. A condition that takes too many steps fails in the same way.

A repo can have up to 50 routes.
