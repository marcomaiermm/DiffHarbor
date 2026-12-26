---
title: CLI Commands
description: Every command of the program, for your terminal, the server and CI.
---

`diffharbor` is one program for the terminal, the server and CI.

## In Your Terminal

See [The CLI](/terminal/cli/) for how to use them.

| Command | What it does |
| --- | --- |
| `diffharbor review` | Reviews your changes on the server. |
| `diffharbor connect <url>` | Saves the server to use. `--token` gives its token. |
| `diffharbor skill` | Prints the skill for coding agents. |
| `diffharbor skill install` | Installs the skill. |
| `diffharbor update` | Installs the latest release. |
| `diffharbor version` | Prints the version. |
| `diffharbor help` | Lists these commands. |

`diffharbor review` takes these options:

| Option | What it does |
| --- | --- |
| `--uncommitted` | Reviews only what isn't committed. Not together with `--base`. |
| `--base <ref>` | Reviews everything since the branch left this one. |
| `--json` | Prints the review as JSON. |
| `--agent` | Prints one JSON object per finding, for agents. |

## On the Server

| Command | What it does |
| --- | --- |
| `diffharbor` | Starts the server, on port 3000. |
| `diffharbor login` | Signs in with a [ChatGPT subscription](/host/models/#a-chatgpt-login). |
| `diffharbor stats` | Prints the [outcomes](/host/stats/) of all repos, or of the one you name. |
| `diffharbor dry` | Reviews `git diff HEAD` in the current folder and prints JSON, without a forge. |

Run them in the container:

```sh
docker compose exec diffharbor diffharbor stats
```

## In CI

`diffharbor ci` reviews the PR of the job it runs in. The [workflows](/ci/overview/) call it for you.

## Exit Codes

A command that fails exits with 1. Findings don't make `diffharbor review` fail.
