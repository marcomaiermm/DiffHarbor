---
title: npm Registries
description: Let the checks install packages from your private registry, without giving the token to the PR's code.
---

`NPM_REGISTRIES` names the registries that the [checks](/repo/checks/) install from. Set it in `.env` for private packages, or for a cache of npm in your network:

```ini
NPM_REGISTRIES=* https://art.corp/npm/all/ <token>, team-a @team-a https://art.corp/npm/team-a/ <token>
```

An entry is `<owner> [@scope] <url> <token>`, and commas separate them.

| Part | Value |
| --- | --- |
| Owner | The repo's owner, or `*` for all. On GitLab, it is `gitlab/<group>`, and on Forgejo `forgejo/<owner>`. |
| Scope | Optional. The entry then serves only packages of that scope. Without one, it replaces the default registry. |
| Token | A token with a colon is read as `user:password`. |

An owner's own entry goes before `*`.

## The Tokens

The tokens stay in the server, and installs go through a proxy there that only reads. Use tokens that can only read all the same.

The PR's code can read the packages themselves while the checks install. A PR from a fork therefore gets none of these registries.

## Debugging

If a registry doesn't answer within 5 seconds, nothing is installed. The review then comes without the type check, linters and tests that need the dependencies, and its footer names the host.

Yarn Berry uses only the default registry. Its scopes come from `.yarnrc.yml`.
