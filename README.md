<p align="center">
  <img src="assets/logo.png" alt="DiffHarbor logo: a lighthouse over waves" width="160">
</p>

<h1 align="center">DiffHarbor</h1>

<p align="center">
  <strong>Self-hosted AI code review for GitHub, GitLab and Forgejo.</strong><br>
  Runs your linters and tests, verifies every finding, posts only what holds up.
</p>

<p align="center">
  <a href="https://marcomaiermm.github.io/DiffHarbor/"><img src="https://img.shields.io/badge/docs-marcomaiermm.github.io-267bbd?style=flat-square" alt="Documentation"></a>
  <a href="LICENSE.md"><img src="https://img.shields.io/badge/license-FSL--1.1--ALv2-blue?style=flat-square" alt="License: FSL-1.1-ALv2"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/marcomaiermm/DiffHarbor?style=flat-square&logo=go&logoColor=white" alt="Go version"></a>
  <a href="https://github.com/marcomaiermm/DiffHarbor/commits/main"><img src="https://img.shields.io/github/last-commit/marcomaiermm/DiffHarbor?style=flat-square" alt="Last commit"></a>
</p>

<p align="center">
  <a href="https://marcomaiermm.github.io/DiffHarbor/"><b>Docs</b></a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#usage">Usage</a> ·
  <a href="#repo-settings">Repo settings</a> ·
  <a href="#security">Security</a>
</p>

---

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/diffharbor-still.webp">
  <img src="assets/diffharbor.avif" alt="DiffHarbor reviews a pull request: a finding comes with the test that fails, the suggested fix is committed, the report maps the change, and a review in the terminal fixes what is left">
</picture>

## Highlights

- A second model checks every finding and drops what doesn't hold up
- Runs your type check, linter and tests, plus golangci-lint, gitleaks, osv-scanner [and more](https://marcomaiermm.github.io/DiffHarbor/repo/checks/)
- After a push, reviews only what changed and resolves fixed threads
- Suggests fixes you can commit from the PR
- Learns from your corrections
- Works with OpenAI, Anthropic, DeepSeek, Bedrock, Azure OpenAI or your own gateway

## Quick start

### Server

```sh
mkdir diffharbor && cd diffharbor &&
  curl -fsSL -o compose.yml https://raw.githubusercontent.com/marcomaiermm/DiffHarbor/main/compose.example.yml &&
  echo "OPENAI_API_KEY=..." > .env   # or ANTHROPIC_API_KEY, DEEPSEEK_API_KEY
```

Put your key into `.env`, then start the server:

```sh
docker compose up -d
docker compose logs diffharbor | grep install/github
```

Open the link on your server's public address to create the GitHub App.

[Full setup](https://marcomaiermm.github.io/DiffHarbor/quick-start/), with HTTPS and Sysbox · [GitLab](https://marcomaiermm.github.io/DiffHarbor/host/gitlab/) · [Forgejo](https://marcomaiermm.github.io/DiffHarbor/host/forgejo/) · [Models](https://marcomaiermm.github.io/DiffHarbor/host/models/) · [CI job](https://marcomaiermm.github.io/DiffHarbor/ci/overview/) instead of a server

### Terminal

Reviews local changes before you push. [CLI docs](https://marcomaiermm.github.io/DiffHarbor/terminal/cli/)

```sh
curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
diffharbor init
diffharbor review
```

## Usage

Reviews run when a PR opens and on every push, by default except for [drafts and PRs into other branches](https://marcomaiermm.github.io/DiffHarbor/repo/scope/). With the server, you can also comment:

```text
@<bot> review               # full review
@<bot> why is this a race?  # any question about the PR
@<bot> learnings            # what the bot has learned
@<bot> forget <text>        # drop a learning
```

[All commands](https://marcomaiermm.github.io/DiffHarbor/review/chat/#commands)

## Repo settings

| File | Content |
|---|---|
| [`review.json`](https://marcomaiermm.github.io/DiffHarbor/reference/review-json/) | Settings, all optional |
| [`.review/rules.md`](https://marcomaiermm.github.io/DiffHarbor/repo/rules/) | What to report and what to leave alone |
| [`.review/skills/`](https://marcomaiermm.github.io/DiffHarbor/repo/rules/#skills) | Review skills |
| [`.review/checks.sh`](https://marcomaiermm.github.io/DiffHarbor/repo/checks/) | Your own checks |

## Security

> [!WARNING]
> The checks and the agent run the PR's code, also for PRs from forks. Install the bot only on repos whose PR authors you trust.

[What a PR's code can reach](https://marcomaiermm.github.io/DiffHarbor/host/security/)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). You sign the [CLA](CLA.md) before your first PR is merged.

## License

[FSL-1.1-ALv2](LICENSE.md): free to use and change, but not to offer as a competing commercial product or service. Each version becomes Apache-2.0 after two years.
