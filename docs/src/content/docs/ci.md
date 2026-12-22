---
title: CI job
description: Review a PR in its own pipeline, in GitHub Actions, Forgejo Actions or GitLab CI, without a server.
---

A job in the PR's pipeline runs the image and reviews the PR it runs for. There is no server, GitHub App or webhook. The job posts the same findings, suggestions, walkthrough and status as the server, reviews only what a push changed and resolves the threads of fixed findings. It doesn't [answer comments or keep learnings](#what-needs-the-server). That needs the server.

## GitHub Actions

`.github/workflows/diffharbor.yml`, with the model key as a repository secret:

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
      - uses: marcomaiermm/DiffHarbor@v0.21.0
        env:
          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
```

<!-- x-release-please-end -->

- It comments as `github-actions[bot]`, with the workflow's `GITHUB_TOKEN`. Keep that token: DiffHarbor finds its walkthrough and findings again by that login, so another account's token in the action's `token` input would post them anew on every push.
- Without `statuses: write` there is no `diffharbor` status. The job's own check says the same.
- A fork's PR gets no secrets and a read-only token in its run, so it isn't reviewed. A Dependabot run isn't either. Don't switch to `pull_request_target` to change that: the review runs the PR's code, and that event would hand a fork's code your secrets.
- github.com only, not GitHub Enterprise Server yet.

## GitLab CI

In `.gitlab-ci.yml`:

<!-- x-release-please-start-version -->

```yaml
include:
  - remote: https://raw.githubusercontent.com/marcomaiermm/DiffHarbor/v0.21.0/ci/gitlab.yml
```

<!-- x-release-please-end -->

Then under Settings → CI/CD → Variables, masked and not protected (merge request pipelines run on unprotected branches):

| Variable | |
|---|---|
| `GITLAB_TOKEN` | A project access token with the Developer role and the `api` scope. Its bot user comments. GitLab.com has these only with Premium or Ultimate: on Free, use the personal access token (`api` scope) of a separate user you add to the project as Developer, not your own, as its comments count as DiffHarbor's. The job's `CI_JOB_TOKEN` can't write comments. |
| A model key | Such as `ANTHROPIC_API_KEY`, see [Models](../configuration/#models). |

- The job `diffharbor` runs in the merge request's pipelines. In a project with branch pipelines only, it runs in those of a branch with an open merge request. Opening one starts no pipeline there: the review comes with the next push, or run the branch's pipeline by hand. A branch pipeline reviews one merge request, the branch's first in the project: for a branch with merge requests into two target branches, use merge request pipelines.
- It runs in the `.post` stage without waiting for other jobs, so it fits any `stages`. GitLab creates no pipeline of `.post` jobs alone, so the job never adds one that would stand in for your tests as the pipeline that must succeed. In a project without other jobs, set `diffharbor: { stage: test }`.
- A branch's reviews run one at a time (`resource_group`). A project that runs a branch and a merge request pipeline for each push reviews it once.
- A newer push's pipeline stops it (`interruptible`, with Auto-cancel redundant pipelines on).
- It sets no `diffharbor` commit status: the job is the pipeline's.
- A fork's pipeline gets none of the project's variables, so it skips. A maintainer can run the pipeline in the project instead, which then reviews the fork's code with them. Merge train pipelines skip: the merge request's own pipelines reviewed it.
- A draft marked ready starts no pipeline. Its review comes with the next push or a pipeline run by hand.
- Self-managed GitLab works: the job reads `CI_SERVER_URL`.

## Forgejo Actions

Copy [`ci/forgejo.yml`](https://github.com/marcomaiermm/DiffHarbor/blob/main/ci/forgejo.yml) to `.forgejo/workflows/diffharbor.yml`. Then under Settings → Actions → Secrets:

| Secret | |
|---|---|
| `FORGEJO_TOKEN` | A bot user's access token (`write:repository`, `write:issue`, `read:user`), the user a collaborator with write access. It comments as that user. |
| A model key | Such as `ANTHROPIC_API_KEY`, see [Models](../configuration/#models). Add it to the step's `env`. |

- It runs on a runner label that runs jobs in containers (`runs-on: docker`), as root.
- It sets the `diffharbor` commit status, like the server.
- A fork's run gets no secrets, so it skips.
- `actions/upload-artifact@v3` keeps the report: Forgejo's artifact store doesn't speak v4.

## The report

The job writes `diffharbor-report.html` into its working directory. The page carries its styles, fonts and scripts, so it opens offline and nothing loads from a CDN. It holds the PR's code, so it is as private as the CI's artifacts.

- **GitHub, Forgejo:** the workflow uploads it as the run's artifact, the HTML file itself, and the walkthrough links the run.
- **GitLab:** `expose_as` links it in the merge request, and the walkthrough links the job's artifact. GitLab shows HTML artifacts in the browser only with GitLab Pages on. Without Pages you download it.
- **Size:** about 1 MB for a PR without graphs, 3.5 MB with them, 5.5 MB with a database diagram. Each language's syntax colors add some: TypeScript about 0.5 MB, Ruby 2.5 MB. Zipped, as GitLab stores artifacts, it is a third of that.
- **On your server:** with `REPORT_URL` and the `REPORT_S3_*` variables of [Report](../configuration/#report), the job writes the report to the bucket instead, with no artifact, and the walkthrough links your DiffHarbor server, which serves it under `/r/`, versions included.

## Pass or fail

- The job passes or fails like the `diffharbor` status. Under `allow_failure` in [review.json](../per-repo/) (`true` by default), it passes even when the review failed. The walkthrough says so. With `"allow_failure": false`, a failed review, files left unreviewed or a conflict with the base branch fail it.
- A job whose token can't read the PR or comment on it fails, before the review spends anything on the model. So does one that got no model key, from a misnamed secret or a protected GitLab variable: it stops before the review starts.
- A skipped PR (draft, bot author, another base branch) passes.
- **Re-run** the job (GitHub) or **retry** it (GitLab) for a full review of the PR, also of one it skipped as a bot's or into another base branch. It does what `@<bot> review` does on the server.

## What needs the server

- Answers to comments and in finding threads, `@<bot>` commands, the walkthrough's **Review again** box and opening [follow-up issues](../how-it-works/#out-of-scope), learnings and outcome stats.
- `review all` for large PRs: a CI job reviews code first up to the size limit.
- Caches: each run starts cold, so the checks install the PR's dependencies every time.

The image is for amd64 runners. The variables of [Configuration](../configuration/) for models, tickets and registries work as the step's `env` (GitHub) or as CI/CD variables (GitLab).

## Security

- **Run the image as root,** as both CIs do by default (GitHub's container actions, GitLab's Docker executor). Then the server's [isolation](../security/) holds: git, the checks and Pi run as the repo's own user and never get the keys or the job's token. git fetches through the local proxy with a fetch-only token, so the token's `contents: write` stays with root.
- **Without root** (Kubernetes with `runAsNonRoot`, OpenShift) everything runs as one user, and the PR's code in the checks can read the job's token and the model keys.
- **The CI's limits apply,** not those of `compose.example.yml`: memory, processes, capabilities and `no-new-privileges`. The image has no setuid binary.
- **Who can push a branch can read the job's secrets** by changing the workflow or `.gitlab-ci.yml` on it. That is how CI secrets work, with or without DiffHarbor. Give the job a model key with a spending limit.
