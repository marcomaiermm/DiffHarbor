---
title: Running the Server
description: Run DiffHarbor with Docker Compose, choose what to keep, give it enough memory and update it.
---

DiffHarbor is one container. The [Quick Start](/quick-start/) sets it up with `compose.example.yml`, and the settings are environment variables in `.env` next to it.

See [Environment Variables](/reference/environment/) for all of them.

## Reaching the Server

DiffHarbor listens on port 3000. Put a reverse proxy with HTTPS in front, as in the [Quick Start](/quick-start/#making-it-reachable), and publish the port only for the proxy. If your proxy opens only some paths, it needs these:

| Path | For | Who needs it |
| --- | --- | --- |
| `/webhook/github`, `/webhook/gitlab`, `/webhook/forgejo` | The webhooks | Your forge |
| `/r/` | [Reports](/host/reports/) | Your team, best behind your sign-in |
| `/reviewing.svg`, `/reviewing-light.svg`, `/reviewing-dark.svg` | The picture in a running review | Everyone, when you use reports |
| `/install/github`, `/install/github/callback` | [Creating the GitHub App](/host/github/) | You |
| `/cli`, `/cli/review` | [The CLI](/terminal/cli/) | Whoever uses it |

For monitoring, `/healthz` answers `200` while the server is up.

## Storage

Keep both volumes, apart from each other:

| Variable | Path in the image | What it holds |
| --- | --- | --- |
| `DATA_DIR` | `/data` | Learnings, outcomes, waiting reviews, reports, logins and the users of the repos. |
| `CACHE_DIR` | `/cache` | Package stores, Go modules and build caches, per repo. |

Without `/cache`, only the next reviews are slower. Back up `/data`, and keep the file private, because it can hold the key of your GitHub App:

```sh
docker compose exec -T diffharbor tar -C /data -cz . > diffharbor-data.tgz
```

## Memory and CPU

The idle server needs about 10 MB. The limits in the Compose file are for installs, type checks and tests:

| Limit | Default |
| --- | --- |
| `mem_limit` | 3 GB |
| `cpus` | 2 |
| `pids_limit` | 4096 |

Raise them for large repos, and when you allow [several jobs at once](/host/queue/).

## Docker for Tests

Tests that start containers, such as with Testcontainers, use the `dind` service. [Sysbox](https://github.com/nestybox/sysbox) on the host isolates it from the machine. If your tests don't need Docker, remove the service and `DOCKER_HOST`.

The PR's code controls that Docker, so keep no secrets in it.

## Updating

The image has a fixed version in `compose.yml`. Raise it to the one of the [latest release](https://github.com/marcomaiermm/DiffHarbor/releases), then run:

```sh
docker compose up -d
```

Waiting reviews survive the restart. Running ones are paused and start again from the beginning. A review that three restarts in a row interrupted is marked as failed, and a push starts it anew.

Give the container at least 25 seconds to stop. The Compose file does that with `stop_grace_period: 30s`. On another platform, such as ECS, raise its stop timeout yourself.

## Debugging

The log shows what each review does, and why something was skipped:

```sh
docker compose logs -f diffharbor
```

A setting that DiffHarbor can't read stops the server at its start, and the last line of the log names it. For everything else, see [Troubleshooting](/host/troubleshooting/).
