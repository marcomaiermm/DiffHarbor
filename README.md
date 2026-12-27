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
  <a href="#per-repo-settings">Per repo</a> ·
  <a href="#security">Security</a>
</p>

---

A small Go server takes the webhook and runs your checks on the changed lines. An agent reviews the diff in a checkout of the PR, and a second model checks every finding against the code before anything is posted.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/diffharbor-still.webp">
  <img src="assets/diffharbor.avif" alt="DiffHarbor reviews a pull request: a finding comes with the test that fails, the suggested fix is committed, the report maps the change, and a review in the terminal fixes what is left">
</picture>

## Highlights

- A second model verifies every finding and drops what it can't back up.
- Runs your repo's type check, linter and tests, and adds tools of its own: golangci-lint, gitleaks, osv-scanner [and more](https://marcomaiermm.github.io/DiffHarbor/repo/checks/).
- A push reviews only what changed. A rebase reviews nothing.
- Fixes come as suggestion blocks you can commit from the PR. Fixed threads get resolved.
- Remembers corrections: tell it once, and the next reviews follow the rule.
- Works with OpenAI, Anthropic, DeepSeek, Bedrock, Azure OpenAI or your own gateway, with fallback to a second provider.
- One container, Go standard library only. Your code stays on your server and with your model provider.

## Quick start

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

- [Your own GitHub App](https://marcomaiermm.github.io/DiffHarbor/host/github/): set it by hand, or add more repos later
- [GitLab instead](https://marcomaiermm.github.io/DiffHarbor/host/gitlab/): `GITLAB_TOKEN`, `/webhook/gitlab`
- [Forgejo instead](https://marcomaiermm.github.io/DiffHarbor/host/forgejo/): `FORGEJO_TOKEN`, `/webhook/forgejo`
- [Other model providers](https://marcomaiermm.github.io/DiffHarbor/host/models/)

### As a CI job

No server: a job in the PR's own pipeline reviews it. On GitHub, with the model key as a secret:

<!-- x-release-please-start-version -->

```yaml
# .github/workflows/diffharbor.yml
on:
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review]
permissions:
  contents: write
  pull-requests: write
  issues: read
concurrency:
  group: diffharbor-${{ github.event.pull_request.number }}
  cancel-in-progress: true
jobs:
  diffharbor:
    runs-on: ubuntu-latest
    steps:
      - uses: marcomaiermm/DiffHarbor@v0.22.0
        env:
          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
```

<!-- x-release-please-end -->

[CI job](https://marcomaiermm.github.io/DiffHarbor/ci/overview/): GitLab CI, the report as an artifact, statuses, security. Answers to comments and learnings need the server.

### From your terminal

`diffharbor review` reviews your local changes before you push, on your server or on one on your own machine. It also works for coding agents (`--agent`, `diffharbor skill install`).

```sh
curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
diffharbor init     # a server here or one you have, a model, your coding agents
diffharbor review
```

[CLI](https://marcomaiermm.github.io/DiffHarbor/terminal/cli/): a server on localhost, scopes, output, what the server gets.

## Usage

Reviews run when a PR opens and on every push. Drafts, bot PRs and PRs into other base branches are [skipped](https://marcomaiermm.github.io/DiffHarbor/repo/scope/). Or ask in a comment:

```text
@<bot> review               # full review
@<bot> review all           # large PR, in parts
@<bot> review quiet         # only critical and major inline (quiet | chill | assertive)
@<bot> why is this a race?  # any question about the PR
@<bot> learnings            # rules the bot has saved
@<bot> forget <text>        # drop a rule
```

Reply in one of the bot's threads to discuss a finding. It answers, checks your fix or concedes.

## Per-repo settings

| File | |
|---|---|
| `.review/rules.md` | What to report and what to leave alone, in prose. |
| `.review/skills/` | Review skills in the [Agent Skills format](https://agentskills.io/specification). |
| `.review/checks.sh` | Your own checks. Their output goes into the review. |
| `review.json` | Settings. All keys are optional. |

```json
{
  "profile": "chill",
  "ignore": ["drizzle/meta", "**/*.fixture.ts"],
  "base_branches": ["develop", "release/*"],
  "packages": {
    "apps/web": { "min_severity": "major" }
  }
}
```

[All keys](https://marcomaiermm.github.io/DiffHarbor/reference/review-json/)

## Security

> [!WARNING]
> The checks and the agent run the PR's code, also for PRs from forks. Install the bot only on repos whose PR authors you trust.

- Forge and model keys stay with root. git, checks and the agent run as an unprivileged user per repo.
- [Exceptions](https://marcomaiermm.github.io/DiffHarbor/host/security/#what-pr-code-can-reach): Bedrock with IAM keys, a ChatGPT login and providers outside the models table. The PR's code can read those during a run.
- Model calls and git fetches go through a local proxy with tokens that expire with the job.
- No lifecycle scripts on install by default.

[Full threat model](https://marcomaiermm.github.io/DiffHarbor/host/security/)

## Documentation

- [How it works](https://marcomaiermm.github.io/DiffHarbor/review/how-it-works/): from the push to the posted findings
- [CI job](https://marcomaiermm.github.io/DiffHarbor/ci/overview/): the review as a job in GitHub Actions, Forgejo Actions or GitLab CI, no server
- [Configuration](https://marcomaiermm.github.io/DiffHarbor/reference/environment/): forges, models, reports, tickets, npm registries
- [Rules and skills](https://marcomaiermm.github.io/DiffHarbor/repo/rules/): tell the review what matters in your repo
- [review.json](https://marcomaiermm.github.io/DiffHarbor/reference/review-json/): every setting of a repo
- [Troubleshooting](https://marcomaiermm.github.io/DiffHarbor/host/troubleshooting/): no review, no answer, a missing finding
- [Security](https://marcomaiermm.github.io/DiffHarbor/host/security/): isolation and what a PR's code can reach
- [Contributing](https://marcomaiermm.github.io/DiffHarbor/reference/development/): tests, lint, `diffharbor dry`

## Contributing

Pull requests are welcome. Before the first one is merged, you sign the [CLA](CLA.md). Bugs, questions, ideas and pull requests: [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[FSL-1.1-ALv2](LICENSE.md). Use it, change it, run it for your company. Don't offer it as a competing product or service. Each version becomes Apache-2.0 after two years.
