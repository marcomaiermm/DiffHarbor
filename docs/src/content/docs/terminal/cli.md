---
title: The CLI
description: Review your local changes in the terminal before you push, on your team's DiffHarbor server or one on your machine.
---

`diffharbor review` reviews what you changed in your checkout, before you push. It runs on a DiffHarbor server, with the same checks, passes and learnings as a PR.

```sh
diffharbor review
```

In a terminal, the review opens in the [terminal UI](/terminal/ui/), where you go through the findings and apply fixes. A review takes 3 to 4 minutes, and one of several thousand lines 10 or more. The next one of the same branch reads only what changed.

## Installing

Run the install script on Linux or macOS:

```sh
curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
```

It puts one binary for x86-64 or arm64 into `~/.local/bin` and checks it against the release's checksums. You need neither sudo nor Docker. On Windows, install it in WSL.

Then set it up:

```sh
diffharbor init
```

It asks where reviews run, which model they use and which coding agents get the [skill](/terminal/agents/). Run it again to change something, because it offers to keep what works.

`diffharbor update` installs the latest release.

## A Server on Your Machine

Without a team server, the CLI runs one on your machine. `diffharbor init` offers it, or you start it directly:

```sh
diffharbor server install
```

It needs Docker or Podman, and no forge. Only your machine reaches the server, on port 3000 or the next free one. Run the command again to upgrade: your data stays, and the old server comes back if the new one doesn't start.

The server takes the [model keys](/host/models/) that are set in your environment and keeps them in a file only you can read. To use a ChatGPT subscription, pick the login in `diffharbor init`.

The provider you pick in `diffharbor init` gets your code, and no other one does, even if its key is still stored.

| Command | What it does |
| --- | --- |
| `diffharbor server status` | Shows the version and whether a model is set up. |
| `diffharbor server logs -f` | Follows the log. |
| `diffharbor server uninstall` | Removes the server and keeps its data and keys. |
| `diffharbor server uninstall --purge` | Deletes the data and the keys too. |

The container gets no Docker, so checks that start containers can't run. On arm64 the image is emulated, which is slower. A rootless Podman doesn't start the server after a reboot until you enable that, and `diffharbor server install` prints how.

## Connecting to a Server

The server makes a token for the CLI on its first start. Read it there:

```sh
docker compose exec -T diffharbor cat /data/cli-token
```

Then connect:

```sh
diffharbor connect https://diffharbor.example.com
```

The command asks for the token, checks it and the address, and saves both in your config directory, such as `~/.config/diffharbor/server.json` on Linux. A script can pass the token with `--token`.

In CI or for an agent, set `DIFFHARBOR_URL` and `DIFFHARBOR_TOKEN` instead.

## Choosing What to Review

Without options, you get everything since your branch left the default branch. Uncommitted and untracked files are included.

| Option | What it does |
| --- | --- |
| `--uncommitted` | Only what isn't committed. |
| `--base develop` | Everything since the branch left `develop`. |

## Reviewing Again

The CLI remembers the last review of each branch. The next one reads only what changed since, and says which earlier findings are fixed. After a rebase, or a merge of the base branch, it reads the changed files whole. If nothing changed, you get the last review again at once, without a model.

What you did with a finding counts too: one you skipped doesn't come back.

Such a review can miss a defect that your change causes in code you left alone. Before a merge, read everything again:

```sh
diffharbor review --full
```

If a quarter of the files left the change, the CLI reviews everything on its own. It also does after you connect to a server at another address. A server older than the CLI always reviews everything.

The reviews are in `~/.local/state/diffharbor`, readable only for you, for 90 days. `diffharbor show` opens the last one of the branch.

## Output

In a pipe or with `--plain`, the CLI prints the review. The findings are grouped by file, and the file with the worst one comes first. What is [out of scope](/review/out-of-scope/) comes last, with the text for an issue. Progress goes to stderr, and `Ctrl C` stops the review on the server too.

| Option | What it does |
| --- | --- |
| `--plain` | Text, also in a terminal. |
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
