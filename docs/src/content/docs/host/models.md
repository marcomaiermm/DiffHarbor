---
title: Models
description: Which models review and verify, how to choose others, and how to use Bedrock, Azure or a gateway.
---

DiffHarbor picks its models by the keys you set. One key is enough:

```ini
ANTHROPIC_API_KEY=...
```

`OPENAI_API_KEY` and `DEEPSEEK_API_KEY` work the same way. [Bedrock](#aws-bedrock) and [Azure](#azure-openai) need a few more variables.

The first provider in this list that has a key does the reviews:

| Provider | Reviews with | Verifies with |
| --- | --- | --- |
| `openai` | `gpt-6.1-terra:high` | `gpt-6-luna:high` |
| `anthropic` | `claude-sonnet-5-6:high` | `claude-haiku-5-5:low` |
| `deepseek` | `deepseek-flash:high` | `deepseek-flash:off` |
| `amazon-bedrock` | `global.anthropic.claude-sonnet-5-6:high` | `global.anthropic.claude-haiku-5-5:low` |
| `azure` | `gpt-6.1-sol:high` | `gpt-6-luna:high` |

## A Second Provider

With two keys, the next provider in the list is the fallback. It takes over for 30 minutes when the first one has an outage or reaches a usage limit.

## Choosing Models

A model is written as `provider/id:level`, with the ids that [Pi](https://github.com/earendil-works/pi) uses. The level is how much it thinks:

```ini
REVIEW_MODEL=openai/gpt-6.1-sol
VERIFY_MODEL=anthropic/claude-haiku-5-5:low
```

Without a level, DiffHarbor picks one per PR. That is `low` for small diffs and `medium` above 8,000 characters. It is `high` above 30,000 characters, or when a path suggests security, payments or migrations.

`FALLBACK_MODEL` and `FALLBACK_VERIFY_MODEL` choose the fallback in the same way.

Other providers that Pi knows work too, such as Google. Add their key, here `GEMINI_API_KEY`, to the service's `environment` in `compose.yml`, and name the model. The PR's code can read such a key during a review. See [Security](/host/security/#what-pr-code-can-reach).

A repo can set `review_model` and `verify_model` in its `review.yaml`. They count only where the server sets none, and the server needs the provider's key.

A repo's [routes](/repo/routes/) choose models for some PRs only. Where you set `REVIEW_MODEL` or `VERIFY_MODEL`, list the models that routes may use all the same:

```ini
ROUTE_MODELS=anthropic/claude-opus-5-5,openai/gpt-6-luna:high
```

A model without a level allows every level. `REVIEW_MODEL` limits the models that review, and `VERIFY_MODEL` only the one that verifies.

A route's model that isn't in the list is left out, and the review's footer says so. The PR then gets the model it would have without the route, which [model inversion](#model-inversion) can change. With a number in the route's `passes`, every pass uses that model. In a list, an extra pass whose model isn't allowed, or that names none, takes the cheaper model of that provider.

## AWS Bedrock

Set the region and a Bedrock API key:

```ini
AWS_REGION=eu-central-1
AWS_BEARER_TOKEN_BEDROCK=...
```

To stay in the EU, choose a model such as `amazon-bedrock/eu.anthropic.claude-sonnet-5-5`.

`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` work too.

:::caution
The PR's code can read IAM keys during a review, while a Bedrock API key stays in the server.
:::

## Azure OpenAI

Set the key and the address of your resource:

```ini
AZURE_OPENAI_API_KEY=...
AZURE_OPENAI_BASE_URL=https://<resource>.openai.azure.com/openai/v1
```

If your deployments have other names than the models, map them:

```ini
AZURE_OPENAI_DEPLOYMENT_NAME_MAP=gpt-6.1-sol=review,gpt-6-luna=verify
```

## A Gateway

To send the calls through LiteLLM or your company's gateway, set its address. The key is then the gateway's:

```ini
OPENAI_BASE_URL=https://llm.example.com/v1
OPENAI_API_KEY=...
```

`ANTHROPIC_BASE_URL` and `DEEPSEEK_BASE_URL` do the same for the other two.

## Model Inversion

A model tends to miss the mistakes of its own kind. **Model inversion** lets another provider review a PR that the review model's provider wrote:

```ini
MODEL_INVERSION=on
```

DiffHarbor switches when that provider's AI wrote at least as many commits as any other AI. It knows Claude Code, Codex and Gemini by the commits' trailers and authors, and leaves out commits that name no AI.

The next provider with a key takes over, even if the server sets `REVIEW_MODEL`. To choose the model, write it instead of `on`. The footer of the walkthrough says when DiffHarbor switched.

A repo decides for itself with `model_inversion`. One that pins a `review_model` never switches.

## A ChatGPT Login

Use API keys. DiffHarbor can also use a ChatGPT subscription, with a model `openai/…` and no `OPENAI_API_KEY`:

```sh
docker compose exec -it diffharbor diffharbor login
```

Check yourself whether your plan's terms allow that for a review bot, because you use it at your own risk. The PR's code can read the login's access token during a review.
