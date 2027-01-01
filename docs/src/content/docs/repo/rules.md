---
title: Rules & Skills
description: Tell the review in prose what to report and what to leave alone, with files in your repo.
---

DiffHarbor reads your rules from `.review/rules.md`. Write what to report and which risks you accept:

```markdown
- Report every query in a loop.
- Money is an integer of cents. Report floats.
- Don't report missing docs on unexported functions.
```

Settings go in `review.yaml`, in the root of the repo. See [review.yaml](/reference/review-json/).

## Files

| File | What it holds |
| --- | --- |
| `.review/rules.md` | Your rules, in prose. |
| `.review/skills/` | Review skills. |
| `.review/checks.sh` | Your own checks. See [Checks](/repo/checks/). |
| `review.yaml` | Settings. Every key is optional. |

DiffHarbor reads all of them from the base branch, so a PR can't change its own review. A change to them counts after the merge.

## AGENTS.md

The `AGENTS.md` in the root goes into the prompt after your rules, or `CLAUDE.md` if there is none. Without a rules file, it stands alone.

In a monorepo, those in the folders above the changed files are added, at most 5.

## Skills

A **skill** is a folder with instructions for one topic, in the [Agent Skills format](https://agentskills.io/specification). The review loads it when the topic comes up.

On GitHub, skills in `.review/skills/` of the repo `<owner>/.github` apply to all of the owner's repos.

## Using Other Files

If your conventions are already written down, point to them:

```yaml
rules: [docs/conventions.md, CONTRIBUTING.md]
skills: docs/review-skills
```

`rules` takes up to 8 files, of which about 8,000 characters in total go into the prompt.

## Different Rules per Package

`packages` overrides settings for a part of the repo. It takes `min_severity`, `profile`, `design` and `tests`. The longest glob that matches wins:

```yaml
packages:
  apps/web:
    min_severity: major
    profile: quiet
  "services/*":
    tests: false
```

## Debugging

A `review.yaml` that doesn't load falls back to the defaults, and the review's footer says so. An unknown key, such as a typo, is ignored without a message, except in a [route](/repo/routes/).

To see such mistakes in your editor, name the schema in the first line:

```yaml
# yaml-language-server: $schema=https://marcomaiermm.github.io/DiffHarbor/review.schema.json
```

In a `review.json`, that is the key `$schema` with the same address.
