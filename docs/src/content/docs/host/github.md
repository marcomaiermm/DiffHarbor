---
title: GitHub
description: Create the GitHub App with one click or by hand, with the permissions and events it needs.
---

DiffHarbor works on GitHub as a GitHub App of your own, which the server creates for you.

## Creating the App

When the server has no App, it logs a setup link with a token at its start:

```sh
docker compose logs diffharbor | grep install/github
```

Open the link on the address GitHub sends webhooks to, and press the button. For an organization, add `&org=<name>` to the link.

GitHub asks you to confirm the App, and then which repos it may review. The server stores the App in `github-app.json` in its data directory and restarts.

Behind a proxy, the page needs the headers `X-Forwarded-Host` and `X-Forwarded-Proto`, which Caddy sends on its own. The page warns you when the address isn't HTTPS.

The token in the link keeps strangers from creating an App on your server. Each start without an App logs a new link.

## Adding Repos

Open `/install/github` again. It leads to GitHub's page for your App, where you choose the repos.

## Starting Over

If you deleted the App on GitHub, delete `github-app.json` in the data directory. After a restart, the log shows a new link.

## Creating It by Hand

Create a GitHub App in your account's or organization's settings:

- **Webhook URL:** `https://<host>/webhook/github`, with a random secret of at least 20 characters.
- **Where can this GitHub App be installed?** Only on this account. Otherwise anyone can have their repos reviewed on your keys.
- **Events:** Pull request, Pull request review comment and Issue comment.

It needs these repository permissions:

| Permission | Access | For |
| --- | --- | --- |
| Contents | read and write | Resolving threads. Reviews themselves get a read-only token. |
| Pull requests | read and write | Comments and reviews |
| Commit statuses | read and write | The status `diffharbor` |
| Issues | read and write | [Issues](/review/out-of-scope/) that someone asks for. With read, the bot writes the text to copy. |
| Checks, Actions | read | The CI runs in the [report](/review/report/) |
| Metadata | read | The people of the repo |

Then set the App in `.env`:

| Variable | Value |
| --- | --- |
| `GITHUB_APP_ID` | The App's ID. |
| `GITHUB_APP_PRIVATE_KEY_B64` | The App's `.pem` file, as base64. |
| `GITHUB_WEBHOOK_SECRET` | The secret of the webhook. |

These win over an App the server has stored.

## Changing Permissions

When a new version needs another permission, change it in the App's settings. It counts once the account's owner has accepted it.

## Debugging

GitHub doesn't repeat a failed webhook, so DiffHarbor fetches those it missed in the last 6 hours, at its start and every 30 minutes.

GitHub lists each webhook with the server's answer in the App's settings, under Advanced. For a PR without a review, see [Troubleshooting](/host/troubleshooting/).
