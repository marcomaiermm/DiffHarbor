---
title: The CLI
description: Review your local changes in the terminal before you push, on your team's DiffHarbor server or one on your machine.
---

`diffharbor review` reviews what you changed in your checkout, before you push. It runs on a DiffHarbor server, with the same checks, passes and learnings as a PR.

```sh
diffharbor review
```

A review takes 3 to 4 minutes. `Ctrl C` stops it, on the server too.

## Installing

Run the install script on Linux or macOS:

```sh
curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
```

It puts one binary for x86-64 or arm64 into `~/.local/bin` and checks it against the release's checksums. You need neither sudo nor Docker. On Windows, install it in WSL.

`diffharbor update` installs the latest release.

## Connecting to a Server

The server makes a token for the CLI on its first start. Read it there:

```sh
docker compose exec -T diffharbor cat /data/cli-token
```

Then connect:

```sh
diffharbor connect https://diffharbor.example.com --token <token>
```

The command checks the address and the token, and saves both in your config directory, such as `~/.config/diffharbor/server.json` on Linux. Without `--token`, it asks for the token.

In CI or for an agent, set `DIFFHARBOR_URL` and `DIFFHARBOR_TOKEN` instead.

## A Server on Your Machine

The Compose file of the [Quick Start](/quick-start/) also works on your own x86-64 machine, without a forge. Delete its `dind` service and the `DOCKER_HOST` line first, unless you have Sysbox. Then change the `ports` line, so that only your machine reaches the server:

```yaml
    ports: ["127.0.0.1:3000:3000"]
```

Start it and connect:

```sh
docker compose up -d
diffharbor connect http://localhost:3000 --token "$(docker compose exec -T diffharbor cat /data/cli-token)"
```

The model key in `.env` pays for these reviews too.

## Choosing What to Review

Without options, you get everything since your branch left the default branch. Uncommitted and untracked files are included.

| Option | What it does |
| --- | --- |
| `--uncommitted` | Only what isn't committed. |
| `--base develop` | Everything since the branch left `develop`. |

## Output

The findings are grouped by file, and the file with the worst one comes first. What is [out of scope](/review/out-of-scope/) comes last, with the text for an issue. Progress goes to stderr.

| Option | What it does |
| --- | --- |
| `--json` | The whole review as one JSON object. |
| `--agent` | One JSON object per finding and line, then a summary. See [Coding Agents](/terminal/agents/). |

## What the Server Gets

The CLI sends your files as a Git commit and leaves your checkout untouched. Files that `.gitignore` excludes stay out.

The first review of a repo sends its whole history, including secrets that were once committed. The server keeps a copy, so later reviews send only what is new.

The server recognizes the repo by its `origin`, such as `github.com/acme/api`. Without one, it is `local/` and the folder's name.

## Learnings and Queue

If the server also reviews the repo's PRs, your review follows the same [learnings](/review/learnings/). It saves none, because those come from the threads of PRs.

PR reviews and answers go first in the [queue](/host/queue/).

## Security

Whoever has the token can run a repo's checks on the server, as a PR does. The reviews of the CLI run as a user of their own, apart from those of PRs and other repos.

Use HTTPS for a server on another machine. Over HTTP, your code and the token travel unencrypted, and `diffharbor connect` warns you.

To change the token, delete `cli-token` in the server's data directory and restart it. Or set your own as `CLI_TOKEN`.
