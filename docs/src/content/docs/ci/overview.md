---
title: The CI Job
description: Review a PR in its own pipeline, without a server, and know what only the server can do.
---

DiffHarbor also runs as a job in the PR's pipeline. There is no server, App or webhook to set up, only a model key.

- [GitHub Actions](/ci/github/)
- [GitLab CI](/ci/gitlab/)
- [Forgejo Actions](/ci/forgejo/)

The job posts the same findings and walkthrough as the server. On a push, it reviews only what changed, and it resolves the threads of fixed findings.

It runs on x86-64 runners.

## What Needs the Server

A job ends with the review, so these need the server:

- Answers to comments, all `@<bot>` commands and the **Review again** box.
- Opening [issues](/review/out-of-scope/) for what is out of scope. The walkthrough has the text to copy.
- [Learnings](/review/learnings/) and [outcomes](/host/stats/).
- `@<bot> review all`. A job reviews code first, up to the size limit.
- Caches. Each run installs the dependencies again.

## Settings

Your repo's `review.json` and rules work as on the server. The [variables](/reference/environment/) for models, tickets and registries work too. Set them as the step's `env`, or as CI/CD variables on GitLab.

## Pass or Fail

By default the job passes even when the review failed, and the walkthrough says what happened. With `"allow_failure": false` in `review.json`, it fails in the same cases as the commit status. See [The Commit Status](/review/findings/#the-commit-status).

A job without a model key fails before the review costs anything. A job whose token can't comment on the PR stops at the first comment that is refused, which is usually before the review too.

A [skipped PR](/repo/scope/) passes. To review it anyway, run the job again. That gives any PR a full review, as `@<bot> review` does on the server. On Forgejo, it needs [forgejo-runner 12.1.0](/ci/forgejo/#running-it-again) or later.

## The Report

The job writes the [report](/review/report/) as `diffharbor-report.html`. The file works offline, and the walkthrough links to it.

It contains the PR's code, so whoever can download the artifact can read that code.

Expect 1 MB for a small PR and up to 5.5 MB for one with graphs and a database diagram. Colors for the code can add a few more.

To put the reports on your server instead, set `REPORT_URL` and the `REPORT_S3_*` variables in the job. The walkthrough then links to your server, with all versions. See [Serving Reports](/host/reports/).

## Security

The job runs the PR's code in its checks. Keep the image running as root, as GitHub and GitLab do by default, because DiffHarbor can then run the checks and the agent as another user without the keys.

:::caution
Without root, such as on OpenShift, everything runs as one user. The PR's code can then read the job's token and the model key.
:::

Whoever can push a branch can change the workflow on it and read the job's secrets, as with every CI secret. Give the job a model key with a spending limit.

The memory and process limits are those of your CI, not those of `compose.example.yml`.
