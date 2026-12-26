---
title: Security
description: Whom to trust, what the PR's code can reach, and how the server keeps keys and repos apart.
---

DiffHarbor runs the code of the PRs it reviews, in your checks and tests and through the agent.

:::caution
Install the bot only on repos whose PR authors you trust, such as your team. That includes the authors of PRs from forks.
:::

On a public repo, list the authors whose PRs are reviewed. Anyone else's PR then waits until a maintainer asks for the review. See [Choosing Authors](/repo/scope/#choosing-authors).

## What Leaves the Server

| Goes to | What | When |
| --- | --- | --- |
| Your model provider | The diff, and code the agent reads | In every review and answer |
| Your forge | Comments and the status | In every review and answer |
| Your tracker and [knowledge sources](/host/knowledge/) | The ticket's name, and names from the changed code | If you set them up |
| Package registries | The names of your dependencies | When the checks install them |
| The OSV database | The names and versions of your dependencies | When a PR changes a manifest or lockfile |

Two more things load in the browser of whoever looks at them. The scripts and fonts of a report on your server come from `cdn.jsdelivr.net`. Without `REPORT_URL`, the picture in a running review comes from this docs site.

The checks and tests of a repo can reach any address the container can.

## What PR Code Can Reach

During a review, the PR's code can use:

- **The network of the container.** On a cloud machine, block `169.254.169.254`, because the metadata service there can hold secrets.
- **Tokens of the job.** With them it can call the model, at most 100 times per key, and fetch the repo it already has. They end with the job.
- **The report pages** at `localhost:3000/r/`, past your sign-in. A page still opens only with the secret in its link.
- **The packages of your private registries,** while the checks install. PRs from forks get none.
- **What the review reads.** That is the ticket, your docs and the issue the PR closes. A finding can quote them into the PR's comments.

In these cases, it can also read a real credential:

- IAM keys for AWS Bedrock. Use a Bedrock API key instead.
- The access token of a [ChatGPT login](/host/models/#a-chatgpt-login). It outlives the review, but the refresh token stays hidden.
- The key of a provider that isn't listed in [Models](/host/models/).

A [gateway](/host/models/#a-gateway) that adds the key itself avoids all three.

## Keys Stay With Root

The server runs as root in its container and holds the keys. Git, the checks and the agent run as another user, with one user per repo. They reach the forge and the model through a proxy that adds the real key and allows only the job's own repo and provider.

## Each Job

- A job starts with a fresh home and temporary folder, and no process of the repo's user outlives it.
- Dependencies are installed without their scripts, unless the repo turns on `install_scripts`.
- A program can't gain more rights in the container, and root has only those it needs.

## Each Repo

Each repo has a cache of its own that other repos can't read or change. The cache stays between jobs, so a PR can change what later jobs of its own repo run.

Back up `uids.json` with the data directory, because the server doesn't start when that file is broken.

## Jobs at Once

With `MAX_JOBS` above 1, jobs run side by side. Each has its own user, but they share these while they run:

- The folders `/tmp`, `/var/tmp` and `/dev/shm`. A PR's code could leave a file there for another job.
- The local network. It could talk to a port that another job opened.
- The list of processes. It shows changed paths, commits and package names of other jobs, but no tokens, prompts or rules.
- Memory, CPU and the number of processes. One PR can starve the others.

That is fine when all repos belong to one team. Keep `MAX_JOBS=1` when they belong to owners who don't trust each other.

A PR from a fork is never reviewed beside another PR of its repo. An answer, or a job of another repo, can still run beside it.

## Issues and Forks

The bot opens an issue only when someone with write access asks. A PR from a fork can't choose the project.

On a public repo, a stranger may have written the issue a PR closes. The prompt marks it as data, and hidden comments in it are removed.

## Reporting a Problem

Report a security problem [privately on GitHub](https://github.com/marcomaiermm/DiffHarbor/security/advisories/new), not as an issue.
