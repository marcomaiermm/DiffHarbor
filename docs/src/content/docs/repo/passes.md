---
title: Extra Passes
description: Let up to two more agents look for problems in a review, for risky changes, for large PRs or for some paths.
---

A **pass** is one run of an agent that looks for problems. A review has one, and you can add up to two more in `review.yaml`:

```yaml
passes:
  - {}
  - when: risky
    focus: security
```

The first entry stands for the normal pass and always runs. The second one here looks for security problems, and only on risky PRs.

The findings of all passes are verified together, and what two of them report is posted once.

## Options

| Key | Meaning |
| --- | --- |
| `model` | The model. Without it, the pass takes a cheaper model of the same provider, such as `openai/gpt-6-luna:high`. |
| `focus` | What it looks for first: `security`, `data`, `contracts` or `design`. |
| `when` | A condition, such as `risky` or `lines > 400`. See [Conditions](/repo/routes/#conditions). |
| `min_lines`, `max_lines` | Run it only on PRs with that many changed lines. |
| `paths` | Globs of changed files it runs for. |
| `again` | `false` leaves out the pass's second look at the diff. That saves about a tenth of its cost. |

The first entry takes only `again`.

`data` stands for races, resources and state. `contracts` stands for callers, API shapes and docs.

With a size and `paths`, one of the two is enough. This entry runs on large PRs, and on every PR that touches the sign-in:

```yaml
min_lines: 400
paths: ["**/auth/**"]
```

`when` always has to hold as well.

When the server sets `REVIEW_MODEL`, the `model` of a pass has no effect. Added passes then use the cheaper model of that provider. Only the passes of a route can use another one, if [`ROUTE_MODELS`](/host/models/#choosing-models) lists it.

For other passes on some PRs only, or another model for the first one, see [Routes](/repo/routes/).

## Risky PRs

DiffHarbor rates a PR from its diff, without a model. These make it risky:

- Migrations and destructive SQL.
- Code for sign-in or permissions.
- SQL built from values.
- Secrets in the code.
- Checks that were removed.

Files in `ignore` count here too.

## Cost and Benefit

We measured a second pass on four PRs of DiffHarbor itself, with 41 known defects:

| Second pass | More defects found | More cost |
| --- | --- | --- |
| `openai/gpt-6-luna:high` | about 1.5 | 14% |
| `openai/gpt-6.1-terra:medium` | about 3 | 80% |

Most of what a second pass finds, the first one found already.
