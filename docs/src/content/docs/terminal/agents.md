---
title: Coding Agents
description: Let your coding agent review its own changes with DiffHarbor and fix what comes up.
---

A coding agent can run DiffHarbor before it commits, and fix the findings on its own. Install the skill that teaches it how:

```sh
diffharbor skill install
```

It goes to the agents it finds: `~/.claude/skills` for Claude Code, and `~/.agents/skills` for Codex, OpenCode and Pi. If it finds none, it goes to `~/.agents/skills`.

`diffharbor skill status` shows what is installed, and `diffharbor skill remove` removes it. Another skill named `diffharbor` stays, unless you install with `--force`.

[Connect the CLI](/terminal/cli/) to a server first, because the agent doesn't guess an address or a token.

## What the Agent Does

1. It runs `diffharbor review --agent`.
2. It fixes every critical and major finding, and smaller ones where the fix is clear.
3. It runs the tests.
4. It reviews once more, fixes what is new, and tells you what it left open.

It stops there, without a third review. A review takes 3 to 5 minutes, and one of a large change 10 or more. Give the command a timeout of 20 minutes.

`diffharbor skill` prints the skill, for an agent that keeps its instructions elsewhere.

## The Output

With `--agent`, each line is one JSON object. The most severe finding comes first:

```json
{"type": "finding", "path": "orders/orders.go", "line": 42, "severity": "major", "title": "...", "body": "...", "suggestion": "..."}
```

`severity` is `critical`, `major`, `minor` or `nit`. `suggestion` is there only when the finding has a fix. `"earlier": true` marks a finding of an [earlier review](/terminal/cli/#reviewing-again) that is still open. The last line counts the findings:

```json
{"type": "summary", "findings": 3, "critical": 0, "major": 1, "minor": 2, "nit": 0}
```

`fixed` in the summary counts the earlier findings that your change settled. `"unchanged": true` says that nothing changed since the last review.

If a part of a large change couldn't be reviewed, the summary lists its files in `not_reviewed`.

Findings don't change the exit code. It says whether the [command itself](/reference/commands/#exit-codes) failed, and the reason then goes to stderr. Defects that are [out of scope](/review/out-of-scope/) aren't in this output, but `--json` has them.

## From a PR

Every review on a PR has a "Prompt to fix all issues", and each finding has its own. Copy one to your agent. The prompt tells it to check a finding against the code first.
