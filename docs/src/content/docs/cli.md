---
title: CLI
description: Review your local changes before you push, from the terminal or a coding agent, on your DiffHarbor server.
---

`diffharbor review` reviews what you changed in your checkout: the branch since its merge-base with the default branch, uncommitted and untracked files too. The review runs on a DiffHarbor server with the same checks, review and verify passes and learnings as a PR's. That can be your team's server or one on your own machine.

## Install

```sh
curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
```

This puts one binary into `~/.local/bin`, checked against the release's checksums. It needs no sudo and no Docker. It runs on Linux and macOS, on x86-64 and arm64. `diffharbor update` installs the latest release.

## Connect to a server

The server keeps a token for the CLI in `DATA_DIR/cli-token`. It makes the token on its first start. `CLI_TOKEN` sets your own token instead.

```sh
docker compose exec -T diffharbor cat /data/cli-token
diffharbor connect https://diffharbor.example.com --token <token>
```

`connect` checks the URL and the token, then saves them to `diffharbor/server.json` in your config dir (0600, `~/.config` on Linux). `DIFFHARBOR_URL` and `DIFFHARBOR_TOKEN` stand in for it, in CI or for an agent.

### A server on your machine

The [quick start](../quick-start/)'s `compose.example.yml` works for this, with no GitHub App or forge token. Publish the port on localhost only:

```yaml
    ports: ["127.0.0.1:3000:3000"]
```

```sh
docker compose up -d # its dind service needs Sysbox on the host; drop dind and DOCKER_HOST if your tests don't need Docker
diffharbor connect http://localhost:3000 --token "$(docker compose exec -T diffharbor cat /data/cli-token)"
```

The model key in `.env` is the server's, as for PR reviews.

## Review

```sh
diffharbor review                 # the branch since main, uncommitted and untracked files too
diffharbor review --uncommitted   # only what isn't committed
diffharbor review --base develop  # since the merge-base with develop
diffharbor review --json          # the review as JSON
diffharbor review --agent         # a JSON line per finding, then a summary line
```

The text output groups the findings by file, the file with the worst finding first. Real defects [out of the change's scope](../how-it-works/#out-of-scope) come last, each with the text for an issue. Progress goes to stderr. A review takes 3–4 minutes. Ctrl-C stops it on the server too.

## Coding agents

```sh
diffharbor skill install
```

This installs the `diffharbor` skill for Claude Code (`~/.claude/skills`), and into `~/.agents/skills` when that exists. The agent runs `diffharbor review --agent`, fixes the critical and major findings, and reviews once more. `diffharbor skill` prints the skill.

## What the server gets

- The CLI commits your work tree as it is, in a git dir of its own. Your checkout, its index and its refs stay untouched. Untracked files that `.gitignore` excludes stay out. A tracked file stays in, and so does whatever the history holds.
- That commit goes up as a git bundle with what came after the base. The first review of a repo sends the whole history, because the server has no copy yet. The server keeps it per repo in its cache, so later reviews send only the new commits.
- The server names the repo after its `origin`, for example `github.com/acme/api`. Without an origin it uses `local/<dir>`.

## Learnings and queue

- A CLI review follows the learnings the server keeps for the repo, when the server reviews that repo's PRs: the same rules its PR reviews follow. A CLI review saves none. Learnings come from replies in a PR's threads.
- CLI reviews wait for the PR reviews and answers queued at the same time. `MAX_JOBS` counts both.

## Security

- The token lets its holder run the repo's checks on the server, as a PR does. Each repo's CLI reviews run as a user of their own, apart from its PR reviews and other repos.
- Use https to a server on another machine. Over http your code and the token travel unencrypted. `connect` warns about that.
- Rotate the token by deleting `DATA_DIR/cli-token` and restarting the server, or by changing `CLI_TOKEN`.
