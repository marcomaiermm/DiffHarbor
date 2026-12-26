---
title: Queue & Parallel Jobs
description: In which order reviews and answers run, how to run several at once, and what survives a restart.
---

A review or an answer is a **job**. By default, DiffHarbor runs one job at a time.

```ini
MAX_JOBS=4
```

`MAX_JOBS` allows more. Raise `mem_limit`, `cpus` and `pids_limit` of the container with it, because all jobs share them.

| `MAX_JOBS` | What runs at once |
| --- | --- |
| `1` (default) | One job after the other. |
| `2` | Jobs of different repos run side by side. An answer doesn't wait for a review. |
| `3` or more | Several PRs of one repo are reviewed at once, up to `MAX_JOBS` minus one. |

Each further review of a repo has a cache of its own, so its first run is slower.

The jobs of one PR never run at once, and a PR from a fork is never reviewed beside another PR of its repo.

:::caution
Jobs that run at once share temporary folders, the local network and the list of processes. Keep `1` if you review repos of owners who don't trust each other. See [Security](/host/security/#jobs-at-once).
:::

## The Order

- Repos take turns, so one with many PRs doesn't hold up the others.
- In a repo, answers go before reviews.
- A review that someone asks for goes before those of a push.
- Reviews of the [CLI](/terminal/cli/) come after everything else.

A newer push replaces a waiting review of the same PR and stops a running one.

## When the Queue Is Full

Up to 100 jobs wait. After that, DiffHarbor refuses webhooks. On GitHub it fetches them later, and on GitLab and Forgejo you ask for the review in a comment.

## Restarts

Waiting reviews and answers survive a restart, and running reviews are paused and start again from the beginning. See [Updating](/host/server/#updating).
