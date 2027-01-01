---
title: Environment Variables
description: Every variable the server, the CI job and the CLI read.
---

The server takes its settings from environment variables. With Docker Compose, put them in `.env` next to `compose.yml`, which hands them to the container. An older `compose.yml` may not list all of them. Then add the line from the current [`compose.example.yml`](https://github.com/marcomaiermm/DiffHarbor/blob/main/compose.example.yml).

What a repo decides for itself is in [review.yaml](/reference/review-json/).

## Forges

| Variable | Meaning |
| --- | --- |
| `GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY_B64`, `GITHUB_WEBHOOK_SECRET` | The [GitHub](/host/github/) App. Leave them empty to have it created. |
| `GITLAB_URL`, `GITLAB_TOKEN`, `GITLAB_WEBHOOK_SECRET` | Your [GitLab](/host/gitlab/), the bot's token and the webhook's secret. |
| `GITLAB_READ_TOKEN` | A token that only fetches code. |
| `GITLAB_FINDINGS` | `review` (default) posts all findings as one review, `discussions` each on its own. |
| `GITLAB_BOT_ALIASES` | Former usernames of the bot, separated by commas. |
| `FORGEJO_URL`, `FORGEJO_TOKEN`, `FORGEJO_WEBHOOK_SECRET` | Your [Forgejo](/host/forgejo/), the bot's token and the webhook's secret. |
| `FORGEJO_READ_TOKEN` | A token that only fetches code. |
| `REVIEW_AUTHORS` | The logins whose PRs are reviewed without asking. See [Choosing Authors](/repo/scope/#choosing-authors). |

## Models

See [Models](/host/models/) for the defaults.

| Variable | Meaning |
| --- | --- |
| `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `DEEPSEEK_API_KEY` | The key of a provider. One is enough. |
| `OPENAI_BASE_URL`, `ANTHROPIC_BASE_URL`, `DEEPSEEK_BASE_URL` | A gateway in front of the provider. |
| `AWS_REGION`, `AWS_BEARER_TOKEN_BEDROCK` | AWS Bedrock with an API key. |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | AWS Bedrock with IAM keys. The PR's code can read them. |
| `AZURE_OPENAI_API_KEY`, `AZURE_OPENAI_BASE_URL` | Azure OpenAI. |
| `AZURE_OPENAI_DEPLOYMENT_NAME_MAP` | Names of your deployments on Azure. |
| `REVIEW_MODEL`, `VERIFY_MODEL` | The models that review and verify. |
| `FALLBACK_MODEL`, `FALLBACK_VERIFY_MODEL` | The models that take over when the others fail. |
| `ROUTE_MODELS` | Models a repo's [routes](/repo/routes/) may use although `REVIEW_MODEL` or `VERIFY_MODEL` is set, separated by commas. |
| `MODEL_INVERSION` | `on` or a model. Lets another provider review what the review model's provider wrote. |

## Context

| Variable | Meaning |
| --- | --- |
| `LINEAR_API_KEY` | [Tickets](/host/tickets/) and documents in Linear. |
| `ITSAPLAN_URL`, `ITSAPLAN_API_KEY` | Tickets in itsaplan. |
| `TICKET_PROVIDER` | `linear` or `itsaplan`. Required with both. |
| `KNOWLEDGE_ADAPTERS` | [Knowledge sources](/host/knowledge/) per owner. |
| `NPM_REGISTRIES` | [Registries](/host/npm-registries/) the checks install from. |

## Reports

| Variable | Meaning |
| --- | --- |
| `REPORT_URL` | The server's own address. Turns on [reports](/host/reports/). |
| `REPORT_S3_URL`, `REPORT_S3_ACCESS_KEY`, `REPORT_S3_SECRET_KEY`, `REPORT_S3_REGION` | A bucket for the reports. |
| `TEMPLATE_DIR` | A folder with your [logo and templates](/host/branding/). |

## Server

| Variable | Meaning |
| --- | --- |
| `MAX_JOBS` | How many [jobs run at once](/host/queue/). The default is `1`. |
| `DATA_DIR`, `CACHE_DIR` | Where data and caches are, `/data` and `/cache` in the image. |
| `DOCKER_HOST` | The Docker that your [tests](/host/server/#docker-for-tests) use. |
| `CLI_TOKEN` | Your own token for the [CLI](/terminal/cli/), instead of the one the server makes. |

## CLI

These are read on your machine:

| Variable | Meaning |
| --- | --- |
| `DIFFHARBOR_URL`, `DIFFHARBOR_TOKEN` | The server and its token, instead of `diffharbor connect`. |
| `DIFFHARBOR_INSTALL_DIR` | Where the install script puts the program. The default is `~/.local/bin`. |
| `DIFFHARBOR_DOWNLOAD` | A mirror of the release's files, for the install script. |
