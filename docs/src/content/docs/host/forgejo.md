---
title: Forgejo
description: Connect Forgejo with a bot user and a webhook, and know where it differs from GitHub.
---

DiffHarbor works on Codeberg and on your own Forgejo. It needs a bot user and a webhook. Gitea's API is similar, but untested.

## Connecting

Create a user for the bot and make it an admin of the repo. Forgejo shows only admins what other users may do, and DiffHarbor uses that to decide who gets an answer.

As a collaborator with write access, the bot can review too, but it doesn't see who belongs to the repo. In an organization's repo, it then answers only the owner. In a user's repo, it treats everyone with write access as a collaborator.

Create an access token for that user with the scopes `write:repository`, `write:issue` and `read:user`. Set these in `.env`:

| Variable | Value |
| --- | --- |
| `FORGEJO_URL` | Your Forgejo. The default is `https://codeberg.org`. |
| `FORGEJO_TOKEN` | The token. Its user is the bot. |
| `FORGEJO_WEBHOOK_SECRET` | A secret you make up. |
| `FORGEJO_READ_TOKEN` | Optional. A token with only `read:repository`, for fetching the code. |

Then add a webhook of the type Forgejo to the repo or organization:

- **URL:** `https://<host>/webhook/forgejo`
- **Content type:** JSON
- **Secret:** the same secret
- **Events:** Issue comment, and Pull request opened, edited, closed and synchronized

## Resolving Threads

From Forgejo 18 on, the bot resolves the thread of a fixed finding, and opens it again when a commit brings the finding back.

Older versions don't allow that. There the bot replies "Addressed in" and counts the thread as resolved, but it stays open on the page.

## Differences From GitHub

- A fix is shown as code below the finding, and you can't commit it from the PR.
- The bot sees your reply in a thread only when you send it with Reply, not as part of a review.
- A draft is a PR whose title starts with `WIP:` or `[WIP]`. Its review starts when you remove that.
- Forgejo repeats a failed webhook only for a short time. If the server was down longer, ask for the review in a comment.

## Debugging

Forgejo lists each webhook with the server's answer at the bottom of the webhook's page. For a PR without a review, see [Troubleshooting](/host/troubleshooting/).

With a second forge on the same server, `REVIEW_AUTHORS` needs `forgejo:` before Forgejo's logins. See [Choosing Authors](/repo/scope/#choosing-authors).
