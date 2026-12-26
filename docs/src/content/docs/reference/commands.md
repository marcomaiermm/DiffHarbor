---
title: CLI Commands
description: Every command of the program, for your terminal, the server and CI.
---

`diffharbor` is one program for the terminal, the server and CI.

## In Your Terminal

See [The CLI](/terminal/cli/) for how to use them.

| Command | What it does |
| --- | --- |
| `diffharbor` | Opens the [terminal UI](/terminal/ui/). |
| `diffharbor init` | Sets up a server, a model and the skill. |
| `diffharbor review` | Reviews your changes on the server. |
| `diffharbor show` | Opens the last review of the branch. |
| `diffharbor connect <url>` | Saves the server to use. `--token` gives its token. |
| `diffharbor server install` | Runs a [server on your machine](/terminal/cli/#a-server-on-your-machine). `--port` and `--runtime` choose the port and Docker or Podman. |
| `diffharbor server status` | Shows whether it runs. |
| `diffharbor server logs` | Prints its log. |
| `diffharbor server uninstall` | Removes it. `--purge` deletes its data and keys too. |
| `diffharbor skill` | Prints the skill for coding agents. |
| `diffharbor skill install` | Installs the skill. |
| `diffharbor skill status` | Shows where it is installed. |
| `diffharbor skill remove` | Removes it. |
| `diffharbor update` | Installs the latest release. |
| `diffharbor version` | Prints the version. |
| `diffharbor help` | Lists these commands. |

`diffharbor review` takes these options:

| Option | What it does |
| --- | --- |
| `--uncommitted` | Reviews only what isn't committed. Not together with `--base`. |
| `--base <ref>` | Reviews everything since the branch left this one. |
| `--full` | Reads everything again, not only what changed since the last review. |
| `--plain` | Prints the review in a terminal too, instead of opening it. |
| `--json` | Prints the review as JSON. |
| `--agent` | Prints one JSON object per finding, for agents. |

`diffharbor show` takes the last three.

## On the Server

| Command | What it does |
| --- | --- |
| `diffharbor serve` | Starts the server, on port 3000. The image runs it. |
| `diffharbor login` | Signs in with a [ChatGPT subscription](/host/models/#a-chatgpt-login). |
| `diffharbor stats` | Prints the [outcomes](/host/stats/) of all repos, or of the one you name. |
| `diffharbor dry` | Reviews `git diff HEAD` in the current folder and prints JSON, without a forge. |

Run them in the container:

```sh
docker compose exec diffharbor diffharbor stats
```

If you start the server with a command of your own, use `diffharbor serve`. Without `serve`, the server starts only outside of a terminal or with `DATA_DIR` set, as in the image.

## In CI

`diffharbor ci` reviews the PR of the job it runs in. The [workflows](/ci/overview/) call it for you.

## Exit Codes

Findings don't make `diffharbor review` fail.

| Code | Meaning |
| --- | --- |
| 0 | Done, with or without findings. |
| 1 | Failed. |
| 2 | Wrong usage, such as an unknown command. |
| 4 | The server isn't reachable. |
| 130 | Interrupted. |
