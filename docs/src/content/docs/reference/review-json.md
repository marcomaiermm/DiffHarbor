---
title: review.yaml
description: Every key of review.yaml, the file with a repo's settings, with its values and default.
---

`review.yaml` in the root of a repo holds its settings. Every key is optional:

```yaml
# yaml-language-server: $schema=https://marcomaiermm.github.io/DiffHarbor/review.schema.json
profile: chill
ignore: [drizzle/meta, "**/*.fixture.ts"]
base_branches: [develop, "release/*"]
packages:
  apps/web:
    min_severity: major
```

DiffHarbor reads the file from the PR's base branch, so a change to it counts after the merge. If it doesn't load, the defaults apply and the review's footer says so. A review in the terminal stops with the error instead. If DiffHarbor can't read the file at all, for example during an outage of your forge, the review fails and its status is red. Otherwise it could miss a stricter setting. Unknown keys are ignored, except in a route.

The first line names the [schema](/review.schema.json), which gives you completion in your editor.

Put a value that starts with `*` or `!` in quotes, because YAML reads those characters as its own.

## File Names

`review.yml` and `review.json` work too, with the same keys. YAML is the better choice, because it takes comments and conditions over several lines.

A repo uses one file. If there are several, the first of `review.yaml`, `review.yml` and `review.json` counts as a whole, and the walkthrough names the ones it ignores. Nothing is merged. A `review.yaml` that is empty or doesn't load gives the defaults, not the settings in `review.json`. One that can't be read makes the review fail, and `review.json` doesn't replace it.

## Findings

See [Findings](/review/findings/).

| Key | Meaning |
| --- | --- |
| `profile` | `quiet`, `chill` (default) or `assertive`. Which findings are inline. |
| `min_severity` | `minor`, `major` or `critical`. Drops what is below. |
| `design` | `inline`, `summary` or `off`. Where design findings go. |
| `allow_failure` | `false` lets the commit status fail. The default is `true`. |
| `gitlab_findings` | `review` or `discussions`. How [GitLab](/host/gitlab/) gets the findings. The default is the server's. |

## What to Review

See [Choosing What to Review](/repo/scope/).

| Key | Meaning |
| --- | --- |
| `ignore` | Globs of files to leave out. `!` takes paths back in. |
| `base_branches` | Globs of branches besides the default one whose PRs are reviewed. |
| `authors` | Logins whose PRs are reviewed without asking. The default is everyone. |
| `drafts` | `manual` (default), `opt_in` or `off`. |

## Rules and Checks

See [Rules & Skills](/repo/rules/) and [Checks](/repo/checks/).

| Key | Meaning |
| --- | --- |
| `rules` | A file or up to 8 files with your rules. The default is `.review/rules.md`. |
| `skills` | The folder with skills. The default is `.review/skills`. |
| `checks` | Your scripts. The default is `.review/checks.sh`. |
| `tests` | `true` or `false`. By default, tests run only when no CI workflow runs them. |
| `install_scripts` | `true` runs the lifecycle scripts of dependencies. |
| `packages` | `min_severity`, `profile`, `design` and `tests` for a part of the repo, by glob. The longest match wins. |

## Size and Passes

See [Large PRs](/repo/large-prs/), [Extra Passes](/repo/passes/) and [Routes](/repo/routes/).

| Key | Meaning |
| --- | --- |
| `large_pr` | `all` (default), `ask` or `off`. When a large PR is reviewed in parts. |
| `max_parts` | 1 to 8, or `auto`. The default is 4. |
| `passes` | Up to 3 passes, the normal one included. |
| `routes` | Other models and passes for some PRs, by path or condition. Unknown keys in a route are refused. |
| `suggest_split` | Suggests splitting a large PR. Off by default. |
| `suggest_split.lines` | Changed lines from which it suggests. |
| `suggest_split.files` | Changed files from which it suggests. |
| `suggest_split.count` | Classes of files that count. The default is `[code]`. |
| `suggest_split.skip` | Globs of files that don't count. |

## Models

See [Models](/host/models/). The provider's key must be on the server.

| Key | Meaning |
| --- | --- |
| `review_model`, `verify_model` | The models, where the server sets none. |
| `model_inversion` | `true` or `false`. The default is the server's `MODEL_INVERSION`. |

## Tickets and Docs

See [Tickets](/host/tickets/), [Out of Scope](/review/out-of-scope/) and [Your Docs & Wiki](/repo/reference-docs/).

| Key | Meaning |
| --- | --- |
| `tickets` | Projects a PR may name. `[]` turns tickets and issues off. |
| `follow_ups` | `text` or `off`. By default, the bot opens an issue when asked. |
| `issue_template` | The template for such an issue, a file on the base branch. |
| `knowledge` | Globs of changed files, each with the knowledge sources to ask. |
| `knowledge_public` | `true` allows knowledge sources in a public repo. |

## Learnings

See [Learnings](/review/learnings/).

| Key | Meaning |
| --- | --- |
| `learnings` | Which learnings a review follows. |
| `learnings.max` | How many of the newest, for the repo and the owner each. The default is 30, at most 100. |
| `learnings.max_age_days` | Leaves out older ones. The default is any age. |
| `learnings.outcomes` | `false` only counts declined findings. The default is `true`. |

## Report

See [The Report](/review/report/).

| Key | Meaning |
| --- | --- |
| `report` | `auto` (default, from 10 changed files), `always` or `off`. |
| `syntax_theme` | The colors of the code. |
| `syntax_theme.light`, `syntax_theme.dark` | A Shiki theme for each scheme. |
