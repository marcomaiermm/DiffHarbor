---
title: GitLab CI
description: The include that reviews each merge request in GitLab CI, the token it needs and how pipelines affect it.
---

Include the job in your `.gitlab-ci.yml`:

<!-- x-release-please-start-version -->

```yaml
include:
  - remote: https://raw.githubusercontent.com/marcomaiermm/DiffHarbor/v0.22.0/ci/gitlab.yml
```

<!-- x-release-please-end -->

Then add two variables under Settings, CI/CD, Variables. Make them masked but not protected, because merge requests run on unprotected branches:

| Variable | Value |
| --- | --- |
| `GITLAB_TOKEN` | A project access token with the Developer role and the scope `api`. |
| `ANTHROPIC_API_KEY` | Your model key, or that of [another provider](/host/models/). |

It works on GitLab.com and on your own GitLab.

## The Token

DiffHarbor comments as the token's bot user, because the job's own `CI_JOB_TOKEN` can't write comments.

On GitLab.com, project access tokens need Premium or Ultimate. On Free, add a separate user to the project as Developer and use its personal access token. Don't use your own, because DiffHarbor would take your comments for its own.

## Which Pipeline Runs It

The job `diffharbor` runs in the pipelines of merge requests. In a project with branch pipelines only, it runs in those of a branch with an open merge request. That has two limits:

- Opening the merge request starts no pipeline. The review comes with the next push, or when you run the pipeline by hand.
- Only one merge request per branch is reviewed. For more, use merge request pipelines.

A draft that is marked ready starts no pipeline either, so its review comes the same way.

The job skips merge trains, because the merge request was already reviewed.

## Stages and Status

The job runs in the stage `.post` and waits for no other job, so it fits any `stages`. GitLab starts no pipeline with `.post` jobs alone. If your project has no other jobs, give it a stage:

```yaml
diffharbor:
  stage: test
```

It sets no `diffharbor` status, because the job is in the pipeline itself.

Reviews of a branch run one at a time. A newer push stops the older review, if "Auto-cancel redundant pipelines" is on.

## The Report

The merge request links the report. GitLab shows it in the browser when GitLab Pages is on, and otherwise you download it.

## Forks

A pipeline of a fork gets none of your variables, so the job skips. A maintainer can run the pipeline in your project instead, but the fork's code then runs with your variables.

See [The CI Job](/ci/overview/) for what needs the server.
