---
title: Knowledge Sources
description: Allow Linear documents or a service of your own as a source of docs for the review, per owner.
---

Repos can let the review read [their docs and wiki](/repo/reference-docs/) without a setup on the server. Every other source has to be allowed there, with `KNOWLEDGE_ADAPTERS` in `.env`:

```ini
KNOWLEDGE_ADAPTERS=acme linear, acme acmewiki https://knowledge.corp/lookup <token>
```

Commas separate the entries. Each starts with the repo's owner, or `*` for all. On GitLab, that is `gitlab/<group>`, and on Forgejo `forgejo/<owner>`.

## Linear

`<owner> linear` lets the owner's repos search the documents your `LINEAR_API_KEY` can read. The key counts for the whole server, so name only owners who may see all of them.

## Your Own Source

`<owner> <name> <url> <token>` adds a service of yours. The repo then uses the name in its `review.json`. See [Knowledge Source API](/reference/remote-adapters/) for what the service has to answer.

A name starts with a letter and has up to 31 lowercase letters, digits and hyphens. `docs`, `wiki`, `linear` and `itsaplan` are taken.

An invalid entry stops the server at its start. The log gives only its number, because the text holds the token.

## What Is Protected

- Tokens stay in the server. Neither the model nor the PR's code sees them.
- Addresses come only from this variable, never from a repo or a PR.
- The server opens no link it finds in a PR, a commit or a ticket.
- PRs from forks and, by default, public repos read nothing.

A source that fails or takes longer than 10 seconds is left out, and the review still runs.
