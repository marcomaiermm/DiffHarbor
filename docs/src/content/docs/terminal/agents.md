---
title: Coding Agents
description: Let your coding agent review its own changes with DiffHarbor and fix what comes up.
---

A coding agent can run DiffHarbor before it commits, and fix the findings on its own. Install the skill that teaches it how:

```sh
diffharbor skill install
```

The skill goes to `~/.claude/skills` for Claude Code, and also to `~/.agents/skills` if that folder exists.

[Connect the CLI](/terminal/cli/) to a server first, because the agent doesn't guess an address or a token.

## What the Agent Does

1. It runs `diffharbor review --agent`.
2. It fixes every critical and major finding, and smaller ones where the fix is clear.
3. It runs the tests.
4. It reviews once more, fixes what is new, and tells you what it left open.

It stops there, without a third review. A review takes 3 to 5 minutes, so give the command a timeout of 10 minutes.

`diffharbor skill` prints the skill, for an agent that keeps its instructions elsewhere.

## The Output

With `--agent`, each line is one JSON object. The most severe finding comes first:

```json
{"type": "finding", "path": "orders/orders.go", "line": 42, "severity": "major", "title": "...", "body": "...", "suggestion": "..."}
```

`severity` is `critical`, `major`, `minor` or `nit`. `suggestion` is there only when the finding has a fix. The last line counts the findings:

```json
{"type": "summary", "findings": 3, "critical": 0, "major": 1, "minor": 2, "nit": 0}
```

If a part of a large change couldn't be reviewed, the summary lists its files in `not_reviewed`.

Findings don't change the exit code. It is 1 when the command itself failed, such as without a connected server, and the reason then goes to stderr. Defects that are [out of scope](/review/out-of-scope/) aren't in this output, but `--json` has them.

## From a PR

Every review on a PR has a "Prompt to fix all issues", and each finding has its own. Copy one to your agent. The prompt tells it to check a finding against the code first.
