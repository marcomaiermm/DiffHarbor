---
title: Forgejo Actions
description: The workflow that reviews each PR in Forgejo Actions, with the bot user and secrets it needs.
---

Copy [`ci/forgejo.yml`](https://github.com/marcomaiermm/DiffHarbor/blob/main/ci/forgejo.yml) into your repo:

```sh
mkdir -p .forgejo/workflows
curl -fsSL -o .forgejo/workflows/diffharbor.yml https://raw.githubusercontent.com/marcomaiermm/DiffHarbor/main/ci/forgejo.yml
```

Then add two secrets under Settings, Actions, Secrets:

| Secret | Value |
| --- | --- |
| `FORGEJO_TOKEN` | An access token of a bot user with write access to the repo. Its scopes are `write:repository`, `write:issue` and `read:user`. |
| `ANTHROPIC_API_KEY` | Your model key. For [another provider](/host/models/), change the step's `env` too. |

DiffHarbor comments as the token's user and sets the `diffharbor` status.

## The Runner

The job needs a runner with the label `docker` that starts containers, and it runs as root in its container.

The report is an artifact of the run. The workflow uploads it with `actions/upload-artifact@v3`, because Forgejo doesn't support v4.

## Forks

The run of a fork gets no secrets, so it skips.

## Running It Again

Running the job again starts a full review, even of a PR that was skipped. That needs forgejo-runner 12.1.0 or later, because older ones don't tell the job that it runs again. There, push a commit instead.

See [The CI Job](/ci/overview/) for what needs the server.
