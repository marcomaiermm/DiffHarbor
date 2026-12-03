---
title: Quick start
description: Run DiffHarbor with Docker Compose.
---

```sh
cp compose.example.yml compose.yml
```

Create `.env` next to it with one model key:

```ini
# or ANTHROPIC_API_KEY, DEEPSEEK_API_KEY, ...
OPENAI_API_KEY=...
```

```sh
docker compose up -d        # listens on :3000
docker compose logs diffharbor | grep install/github
```

Open that link on your server's public address, `https://<host>/install/github?token=...`, and press the button. GitHub creates the App with its permissions, events and webhook, and asks which repos it may review. The server stores the App in `DATA_DIR` and restarts with it. Only `/webhook/github` needs to be reachable from GitHub.

- [Your own GitHub App](../configuration/#github): set it by hand, or add more repos later
- [GitLab instead](../configuration/#gitlab): `GITLAB_TOKEN`, `/webhook/gitlab`
- [Other model providers](../configuration/#models)

:::caution
The checks and the agent run the PR's code, also for PRs from forks. Install the bot only on repos whose PR authors you trust. See [Security](../security/).
:::
