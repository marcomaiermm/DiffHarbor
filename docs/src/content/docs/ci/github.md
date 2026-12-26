---
title: GitHub Actions
description: The workflow that reviews each PR in GitHub Actions, with its permissions and limits.
---

Add your model key as a repository secret, then this workflow as `.github/workflows/diffharbor.yml`:

<!-- x-release-please-start-version -->

```yaml
name: DiffHarbor
on:
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review]
permissions:
  contents: write # resolving the threads of fixed findings needs it; read works without that
  pull-requests: write
  statuses: write # the diffharbor status; leave it out for none
  issues: read # the issue a PR closes
  checks: read # the report's CI section
  actions: read
concurrency: # a push stops the review of the head before it
  group: diffharbor-${{ github.event.pull_request.number }}
  cancel-in-progress: true
jobs:
  diffharbor:
    runs-on: ubuntu-latest
    steps:
      - uses: marcomaiermm/DiffHarbor@v0.21.1
        env:
          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
```

<!-- x-release-please-end -->

For another provider, change the key in `env`. See [Models](/host/models/). The report is an artifact of the run, which the walkthrough links.

## The Token

DiffHarbor comments as `github-actions[bot]`, with the workflow's own token. Keep that token, because DiffHarbor finds its earlier comments by that name. With another account's token, it would post all findings again on every push.

Without `statuses: write`, there is no `diffharbor` status, but the job's own check shows the same.

## Forks

GitHub gives the run of a fork or of Dependabot no secrets, so those PRs aren't reviewed.

:::caution
Don't switch to `pull_request_target` to change that. The review runs the PR's code, and that event would hand a stranger's code your secrets.
:::

To review forks, use the [server](/quick-start/) with a list of [authors](/repo/scope/#choosing-authors).

## Limits

The action works on github.com only, not on GitHub Enterprise Server. See [The CI Job](/ci/overview/) for what else needs the server.
