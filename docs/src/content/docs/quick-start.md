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
- [No server](../ci/): a job in GitHub Actions or GitLab CI reviews the PR

## On a fresh server

[`deploy/cloud-init.yml`](https://github.com/marcomaiermm/DiffHarbor/blob/main/deploy/cloud-init.yml) sets up a new Ubuntu 24.04 server: Docker, sysbox for the checks' Docker, Caddy with HTTPS in front, and the compose above. It needs DiffHarbor 0.16.0 or later: earlier releases have no `/install/github`.

1. Fill `DOMAIN` and one model key in the file.
2. Create the server and paste the file into **Cloud config** in the creation form (on other clouds: user data). On Hetzner Cloud: x86, not Arm (the image is amd64), 8 GB RAM, image Ubuntu 24.04 or the Docker CE app, and a firewall with only 22, 80 and 443 open.
3. Point your domain's A record at the server's address. Caddy gets the certificate once it does.
4. A few minutes later, read the setup link:

   ```sh
   ssh root@<server> 'cd /opt/diffharbor && docker compose logs diffharbor | grep install/github'
   ```

   Where root can't log in, use the image's user and `sudo docker compose ...`. Open the link with your domain as `<host>`.

The cloud's metadata service hands this file, keys included, to anyone on the server who asks. The file drops all container traffic to it, so the PR code in the checks can't read it.

:::caution
The checks and the agent run the PR's code, also for PRs from forks. Install the bot only on repos whose PR authors you trust. See [Security](../security/).
:::
