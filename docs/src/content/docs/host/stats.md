---
title: Outcomes & Cost
description: See what became of the findings of closed PRs, and what the models cost per month.
---

DiffHarbor counts what became of its findings, and what each review cost. Print the outcomes on the server:

```sh
docker compose exec diffharbor diffharbor stats acme/api
```

Without a repo, you get all of them. A project on GitLab is written as `gitlab/group/project`.

## Outcomes

When a PR closes, each finding with a thread gets one outcome:

| Outcome | What happened |
| --- | --- |
| addressed | A push fixed it, and the bot said so. |
| accepted | Someone gave it a 👍. |
| dismissed | Someone gave it a 👎. |
| resolved | Someone resolved the thread. That can mean fixed or declined. |
| ignored | It is still open. |

Only votes of people who can push count, and a PR counts once, however often it closes.

The output shows them by repo, severity, profile, version and model. Each row ends with the share that was addressed or accepted. Below 30 findings it says `few`, because the share means little then.

## Decisions

Replies often say more than the state of a thread. DiffHarbor notes what a reply decided:

| Decision | What the reply said |
| --- | --- |
| fixed | It is fixed, or about to be. |
| wrong | The finding is incorrect. |
| intended | The code is meant to be that way. |
| unlikely | The case doesn't happen in practice. |
| deferred | A ticket or another PR takes it. |
| declined | It won't be fixed, for another reason or none. |

Only the last reply of someone who can push counts.

What you declined, the bot doesn't report again. See [Declined Findings](/review/learnings/#declined-findings).

## Cost

Each review and answer that called a model adds a line to `usage/<yyyy-mm>.jsonl` in the data directory. With `jq` on your machine, this adds up a month by kind of job:

```sh
docker compose exec -T diffharbor cat /data/usage/2026-12.jsonl |
  jq -s 'group_by(.job) | map({job: .[0].job, runs: length, cost: (map(.cost) | add)})'
```

A line has these, among others:

- The kind of job, the PR and the result.
- How long the job waited and how long each stage took.
- The model, tokens and cost of each pass.
- How many findings the verification kept and dropped.

The cost is computed from the tokens, so your provider's bill can differ. If `unread` isn't 0, some calls couldn't be read, and the real cost is higher.

The files hold only counts and names, never what a prompt or an answer said.
