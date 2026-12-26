---
title: GitLab
description: Connect GitLab with a token and a webhook, choose how findings are posted, and change the token later.
---

DiffHarbor works on GitLab.com and on your own GitLab. It needs a token and a webhook.

## Connecting

Create a project or group access token with the scope `api` and at least the Developer role. The token of a separate bot user works too.

Set these in `.env`:

| Variable | Value |
| --- | --- |
| `GITLAB_URL` | Your GitLab. The default is `https://gitlab.com`. |
| `GITLAB_TOKEN` | The token. Its user is the bot. |
| `GITLAB_WEBHOOK_SECRET` | A secret you make up. |
| `GITLAB_READ_TOKEN` | Optional. A token with only `read_repository`, for fetching the code. |

Then add a webhook to the project or group:

- **URL:** `https://<host>/webhook/gitlab`
- **Secret token:** the same secret
- **Triggers:** Merge request events and Comments

## How Findings Are Posted

By default, all findings of a review arrive as one review, with one email. The summary is a note of its own.

`GITLAB_FINDINGS=discussions` posts each finding on its own, with an email each. A repo can choose for itself with `gitlab_findings` in its `review.json`.

Give the bot an account of its own. If a person has draft comments on it when a review starts, the findings are posted one by one. Drafts written during the review are published with it.

A finding that GitLab can't place on a line goes into the summary.

## Changing the Token

A new token can come with a new bot user. That user doesn't know the threads and walkthroughs of the old one, so every open merge request would start over.

Name the old users to prevent that, separated by commas:

```ini
GITLAB_BOT_ALIASES=project_12_bot_ab12,old-review-bot
```

The new user then posts a walkthrough of its own that continues the old one. Fixes and answers in the old threads work as before. The old walkthrough stays as it was, even if it says that a review is running.

DiffHarbor trusts what the walkthroughs of these users say, so list only your own bots.

## Differences From GitHub

- Only maintainers and owners can tick boxes in the walkthrough. Developers comment `@<bot> review` or `@<bot> issue 1` instead.
- A large merge request has no box for a review in parts. Comment `@<bot> review all`.
- GitLab repeats a failed webhook only for a short time. If the server was down longer, ask for the review in a comment.
- Maintainers count as members and developers as collaborators. That decides, for example, who can drop the group's [learnings](/review/learnings/).

## Debugging

GitLab lists each webhook with the server's answer in the webhook's settings, under Recent events. It turns off a webhook that failed several times. For a merge request without a review, see [Troubleshooting](/host/troubleshooting/).
