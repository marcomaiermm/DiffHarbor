---
title: Troubleshooting
description: Why a PR got no review, why the bot doesn't answer, why a finding is missing, and what to do about each.
---

Most answers are in one of two places. The walkthrough in the PR says why a review was skipped or failed, and the server's log says the rest:

```sh
docker compose logs -f diffharbor
```

## No Walkthrough

If a new PR gets no comment at all, check these in order:

1. **It is a draft.** Mark it ready, or comment `@<bot> review`. See [Drafts](/repo/scope/#drafts).
2. **The bot has no access to the repo.** On GitHub, open `/install/github` on your server and choose the repo. On GitLab and Forgejo, the webhook has to be on the repo or its group.
3. **The webhook doesn't arrive.** Your forge lists what it sent and what the server answered. Nothing or a timeout means that it can't [reach the server](/host/server/#reaching-the-server). The answer `401` means that the secrets differ.
4. **Another review is running.** The server does one job at a time by default. See [Queue & Parallel Jobs](/host/queue/).

| Forge | Where it lists the webhooks |
| --- | --- |
| GitHub | The App's settings, under Advanced |
| GitLab | Settings, Webhooks, Edit, under Recent events |
| Forgejo | Settings, Webhooks, at the bottom of the webhook's page |

GitLab turns off a webhook that failed several times. Its page then says so, and a successful test turns it on again.

## Review Skipped

The walkthrough names the reason, and the status is green. `@<bot> review` reviews the PR anyway.

| Reason | How to review such PRs always |
| --- | --- |
| base branch | Add the branch to [`base_branches`](/repo/scope/#choosing-branches). |
| bot author | Not possible. PRs opened by a bot account need the comment. |
| author not in the list | Add the login to [`authors`](/repo/scope/#choosing-authors) or `REVIEW_AUTHORS`, whichever the walkthrough names. |

## Review Failed

Push again or comment `@<bot> review`. If it fails again, the log has the reason, such as a refused model key. For outages and usage limits, set up a [second provider](/host/models/#a-second-provider) that takes over.

If the walkthrough says that `review.yaml` couldn't be read, the forge didn't give DiffHarbor the file from the base branch. The log has the forge's answer. `401` or `403` means that the token may not read the repo's contents, and `5xx` or `429` is an outage or a rate limit. The status is red even with `allow_failure`, because DiffHarbor can't know that setting then.

If tests or type checks are killed, the container needs [more memory](/host/server/#memory-and-cpu).

## No Answer to a Comment

The bot answers only people who belong to the repo or its organization. For everyone else, the log has a line like this one:

```text
acme/api#12 comment 4711 by mallory skipped: access ""
```

If it ignores your own team on Forgejo, make the bot an admin of the repo. On Forgejo, it also doesn't see a reply that is part of a review. See [Forgejo](/host/forgejo/).

A [CI job](/ci/overview/#what-needs-the-server) never answers.

## A Finding Is Missing

If you expected a finding that has no thread, it may be one of these:

- It is folded in the review's summary. See [Inline and Folded](/review/findings/#inline-and-folded).
- It is below `min_severity`.
- Someone declined it in an earlier PR. `@<bot> learnings` lists those.
- It is within 5 lines of an existing thread.
- Its file is in `ignore`, or the PR is too large. The walkthrough lists the files that weren't reviewed.
- The verifier dropped it, or the model missed it. A review doesn't find every defect.

## Settings Have No Effect

`review.yaml` and the rules come from the base branch, so a change counts after the merge. If the file doesn't load, the review's footer says so. An unknown key is ignored without a message, but in a [route](/repo/routes/#debugging) it keeps the file from loading. If the repo has more than one settings file, only [the first](/reference/review-json/#file-names) counts, and the walkthrough says so. The [schema](/repo/rules/#debugging) shows typos in your editor.

## The Server Doesn't Start

The last line of the log names the setting that DiffHarbor can't read. If Docker reports the runtime `sysbox-runc`, install Sysbox or remove the `dind` service. See [Docker for Tests](/host/server/#docker-for-tests).
